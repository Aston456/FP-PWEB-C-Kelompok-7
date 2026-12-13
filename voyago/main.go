package main

import (
	"html/template"
	"log"
	"net/http"
	"time"

	"voyago/internal/core"
)

var tpl = template.Must(
	template.New("").Funcs(template.FuncMap{
		"inc": func(i int) int { return i + 1 },
	}).ParseGlob("templates/*.html"))

func toCoreSession(s Session) core.SessionInfo {
	return core.SessionInfo{
		UserID: s.UserID,
		Name:   s.Name,
		Role:   s.Role,
		CSRF:   s.CSRF,
	}
}

func wrapProtected(fn func(w http.ResponseWriter, r *http.Request, s core.SessionInfo)) protectedHandler {
	return func(w http.ResponseWriter, r *http.Request, s Session) {
		fn(w, r, toCoreSession(s))
	}
}

func main() {
	connectDB()
	defer db.Close()
	go cleanupSessions()

	coreH := core.NewHandler(&core.Deps{
		DB: db,
		Tpl: func(w http.ResponseWriter, name string, data any) error {
			return tpl.ExecuteTemplate(w, name, data)
		},
		StartSession: func(w http.ResponseWriter, id int, name, role string) core.SessionInfo {
			created := startSession(w, Session{
				UserID: id,
				Name:   name,
				Role:   role,
			})
			return toCoreSession(created)
		},
		EndSession:    endSession,
		HashPassword:  hashPassword,
		CheckPassword: checkPassword,
		MySQLErrNo:    mysqlErrNo,
	})

	mux := http.NewServeMux()

	mux.HandleFunc("/login", coreH.LoginHandler)
	mux.HandleFunc("/logout", coreH.LogoutHandler)
	mux.HandleFunc("POST /api/login", coreH.APILoginHandler)
	mux.HandleFunc("/register", coreH.RegisterHandler)

	mux.HandleFunc("GET /{$}", requireLogin(wrapProtected(coreH.DashboardHandler)))
	mux.HandleFunc("POST /trips", requireLogin(wrapProtected(coreH.CreateTripHandler)))
	mux.HandleFunc("/users", requireAdmin(wrapProtected(coreH.UsersHandler)))
	mux.HandleFunc("POST /users", requireAdmin(wrapProtected(coreH.CreateUserHandler)))

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           securityHeaders(limitBody(mux)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	log.Println("Server running at http://localhost:8080")
	log.Fatal(srv.ListenAndServe())
}