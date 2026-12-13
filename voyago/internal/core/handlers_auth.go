package core

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
)

type SessionInfo struct {
	UserID int    `json:"user_id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	CSRF   string `json:"csrf,omitempty"`
}

type Deps struct {
	DB            *sql.DB
	Tpl           func(w http.ResponseWriter, name string, data any) error
	StartSession  func(w http.ResponseWriter, id int, name, role string) SessionInfo
	EndSession    func(w http.ResponseWriter, r *http.Request)
	HashPassword  func(plain string) (string, error)
	CheckPassword func(hash, plain string) bool
	MySQLErrNo    func(err error) uint16
}

type Handler struct {
	deps *Deps
}

func NewHandler(deps *Deps) *Handler {
	return &Handler{deps: deps}
}

type UserRecord struct {
	ID    int
	Name  string
	Email string
	Role  string
}

func (h *Handler) LoginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		_ = h.deps.Tpl(w, "login.html", map[string]any{
			"Error": "",
		})
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	email := strings.TrimSpace(strings.ToLower(r.FormValue("email")))
	password := r.FormValue("password")

	if email == "" || password == "" {
		_ = h.deps.Tpl(w, "login.html", map[string]any{
			"Error": "Email dan password wajib diisi.",
		})
		return
	}

	var id int
	var name, passHash, role string
	err := h.deps.DB.QueryRow(
		"SELECT id, name, password_hash, role FROM users WHERE email = ? LIMIT 1",
		email,
	).Scan(&id, &name, &passHash, &role)

	if err != nil || !h.deps.CheckPassword(passHash, password) {
		_ = h.deps.Tpl(w, "login.html", map[string]any{
			"Error": "Email atau password salah.",
		})
		return
	}

	_ = h.deps.StartSession(w, id, name, role)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handler) APILoginHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeCoreJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}

	email := strings.TrimSpace(strings.ToLower(req.Email))
	if email == "" || req.Password == "" {
		writeCoreJSON(w, http.StatusBadRequest, map[string]string{"error": "email dan password wajib diisi"})
		return
	}

	var id int
	var name, passHash, role string
	err := h.deps.DB.QueryRow(
		"SELECT id, name, password_hash, role FROM users WHERE email = ? LIMIT 1",
		email,
	).Scan(&id, &name, &passHash, &role)

	if err != nil || !h.deps.CheckPassword(passHash, req.Password) {
		writeCoreJSON(w, http.StatusUnauthorized, map[string]string{"error": "kredensial tidak valid"})
		return
	}

	created := h.deps.StartSession(w, id, name, role)
	writeCoreJSON(w, http.StatusOK, map[string]any{
		"message": "login berhasil",
		"user": SessionInfo{
			UserID: created.UserID,
			Name:   created.Name,
			Role:   created.Role,
		},
		"csrf": created.CSRF,
	})
}

func (h *Handler) RegisterHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "",
		})
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	email := strings.TrimSpace(strings.ToLower(r.FormValue("email")))
	password := r.FormValue("password")
	confirmPassword := r.FormValue("confirm_password")

	if name == "" || email == "" || len(password) < 6 {
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "Nama, email, dan password (minimal 6 karakter) wajib diisi.",
		})
		return
	}

	if confirmPassword != "" && password != confirmPassword {
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "Konfirmasi password tidak cocok.",
		})
		return
	}

	var existingID int
	err := h.deps.DB.QueryRow("SELECT id FROM users WHERE email = ? LIMIT 1", email).Scan(&existingID)
	if err == nil {
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "Email sudah terdaftar.",
		})
		return
	} else if err != sql.ErrNoRows {
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "Gagal memeriksa data user.",
		})
		return
	}

	hashed, err := h.deps.HashPassword(password)
	if err != nil {
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "Gagal memproses password.",
		})
		return
	}

	_, err = h.deps.DB.Exec(
		"INSERT INTO users (name, email, password_hash, role) VALUES (?, ?, ?, ?)",
		name, email, hashed, "member",
	)
	if err != nil {
		if h.deps.MySQLErrNo != nil && h.deps.MySQLErrNo(err) == 1062 {
			_ = h.deps.Tpl(w, "register.html", map[string]any{
				"Error": "Email sudah terdaftar.",
			})
			return
		}
		_ = h.deps.Tpl(w, "register.html", map[string]any{
			"Error": "Gagal menyimpan akun baru.",
		})
		return
	}

	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *Handler) LogoutHandler(w http.ResponseWriter, r *http.Request) {
	h.deps.EndSession(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *Handler) UsersHandler(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	rows, err := h.deps.DB.Query("SELECT id, name, email, role FROM users ORDER BY id ASC")
	if err != nil {
		http.Error(w, "Gagal mengambil data user", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var users []UserRecord
	for rows.Next() {
		var u UserRecord
		if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.Role); err == nil {
			users = append(users, u)
		}
	}

	_ = h.deps.Tpl(w, "users.html", map[string]any{
		"User":  s,
		"CSRF":  s.CSRF,
		"Users": users,
		"Error": "",
	})
}

func (h *Handler) CreateUserHandler(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	name := strings.TrimSpace(r.FormValue("name"))
	email := strings.TrimSpace(strings.ToLower(r.FormValue("email")))
	password := r.FormValue("password")
	role := strings.TrimSpace(r.FormValue("role"))

	if role != "admin" && role != "trip_leader" && role != "member" {
		role = "member"
	}

	if name == "" || email == "" || len(password) < 6 {
		http.Error(w, "Nama, email, dan password (min. 6 karakter) wajib diisi", http.StatusBadRequest)
		return
	}

	hash, err := h.deps.HashPassword(password)
	if err != nil {
		http.Error(w, "Gagal mengenkripsi password", http.StatusInternalServerError)
		return
	}

	_, err = h.deps.DB.Exec(
		"INSERT INTO users (name, email, password_hash, role) VALUES (?, ?, ?, ?)",
		name, email, hash, role,
	)
	if err != nil {
		if h.deps.MySQLErrNo != nil && h.deps.MySQLErrNo(err) == 1062 {
			http.Error(w, "Email sudah terdaftar", http.StatusConflict)
			return
		}
		http.Error(w, "Gagal menyimpan user baru", http.StatusInternalServerError)
		return
	}

	_ = s
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func writeCoreJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}