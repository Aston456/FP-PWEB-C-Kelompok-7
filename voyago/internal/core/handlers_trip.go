package core

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type TripItem struct {
	ID              int
	Title           string
	DestinationCity string
	CountryCode     string
	BaseCurrency    string
	StartDate       string
	EndDate         string
	TotalBudget     float64
	CreatedBy       int
	CreatorName     string
}

func (h *Handler) canManageTrip(s SessionInfo, createdBy int) bool {
	return s.Role == "admin" || s.UserID == createdBy
}

func (h *Handler) DashboardHandler(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	rows, err := h.deps.DB.Query(`
		SELECT t.id, t.title, t.destination_city, t.country_code, t.base_currency,
		       DATE_FORMAT(t.start_date, '%Y-%m-%d'),
		       DATE_FORMAT(t.end_date, '%Y-%m-%d'),
		       COALESCE(b.total_budget, 0),
		       t.created_by, u.name
		FROM trips t
		JOIN users u ON t.created_by = u.id
		LEFT JOIN budgets b ON b.trip_id = t.id
		ORDER BY t.id DESC
	`)
	if err != nil {
		http.Error(w, "Gagal memuat daftar trip", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var trips []TripItem
	for rows.Next() {
		var t TripItem
		if err := rows.Scan(
			&t.ID, &t.Title, &t.DestinationCity, &t.CountryCode, &t.BaseCurrency,
			&t.StartDate, &t.EndDate, &t.TotalBudget, &t.CreatedBy, &t.CreatorName,
		); err == nil {
			trips = append(trips, t)
		}
	}

	_ = h.deps.Tpl(w, "dashboard.html", map[string]any{
		"User":  s,
		"CSRF":  s.CSRF,
		"Trips": trips,
		"Error": "",
	})
}

func (h *Handler) CreateTripHandler(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	city := strings.TrimSpace(r.FormValue("destination_city"))
	country := strings.ToUpper(strings.TrimSpace(r.FormValue("country_code")))
	currency := strings.ToUpper(strings.TrimSpace(r.FormValue("base_currency")))
	startStr := strings.TrimSpace(r.FormValue("start_date"))
	endStr := strings.TrimSpace(r.FormValue("end_date"))
	budgetStr := strings.TrimSpace(r.FormValue("total_budget"))

	if country == "" {
		country = "ID"
	}
	if currency == "" {
		currency = "IDR"
	}

	if title == "" || city == "" || startStr == "" || endStr == "" {
		http.Error(w, "Judul, kota tujuan, tanggal mulai, dan tanggal selesai wajib diisi", http.StatusBadRequest)
		return
	}

	startDate, err1 := time.Parse("2006-01-02", startStr)
	endDate, err2 := time.Parse("2006-01-02", endStr)
	if err1 != nil || err2 != nil || endDate.Before(startDate) {
		http.Error(w, "Format tanggal tidak valid atau tanggal selesai lebih awal dari mulai", http.StatusBadRequest)
		return
	}

	totalBudget := 0.0
	if budgetStr != "" {
		parsed, err := strconv.ParseFloat(budgetStr, 64)
		if err != nil || parsed < 0 {
			http.Error(w, "Nominal budget awal tidak valid", http.StatusBadRequest)
			return
		}
		totalBudget = parsed
	}

	tx, err := h.deps.DB.Begin()
	if err != nil {
		http.Error(w, "Gagal memulai transaksi database", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	res, err := tx.Exec(`
		INSERT INTO trips (title, destination_city, country_code, base_currency, start_date, end_date, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, title, city, country, currency, startStr, endStr, s.UserID)
	if err != nil {
		http.Error(w, "Gagal menyimpan trip", http.StatusInternalServerError)
		return
	}

	tripID, err := res.LastInsertId()
	if err == nil && tripID > 0 {
		_, _ = tx.Exec(
			"INSERT INTO budgets (trip_id, total_budget, currency) VALUES (?, ?, ?)",
			tripID, totalBudget, currency,
		)
	}

	if err := tx.Commit(); err != nil {
		http.Error(w, "Gagal menyimpan perubahan trip", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handler) UpdateTripHandler(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tripID, err := strconv.Atoi(strings.TrimSpace(r.FormValue("id")))
	if err != nil || tripID <= 0 {
		http.Error(w, "ID trip tidak valid", http.StatusBadRequest)
		return
	}

	var createdBy int
	err = h.deps.DB.QueryRow("SELECT created_by FROM trips WHERE id = ?", tripID).Scan(&createdBy)
	if err == sql.ErrNoRows {
		http.Error(w, "Trip tidak ditemukan", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Gagal memeriksa trip", http.StatusInternalServerError)
		return
	}

	if !h.canManageTrip(s, createdBy) {
		http.Error(w, "403 - Anda tidak berhak mengubah trip ini", http.StatusForbidden)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	city := strings.TrimSpace(r.FormValue("destination_city"))
	country := strings.ToUpper(strings.TrimSpace(r.FormValue("country_code")))
	currency := strings.ToUpper(strings.TrimSpace(r.FormValue("base_currency")))
	startStr := strings.TrimSpace(r.FormValue("start_date"))
	endStr := strings.TrimSpace(r.FormValue("end_date"))
	budgetStr := strings.TrimSpace(r.FormValue("total_budget"))

	if country == "" {
		country = "ID"
	}
	if currency == "" {
		currency = "IDR"
	}
	if title == "" || city == "" || startStr == "" || endStr == "" {
		http.Error(w, "Judul, kota tujuan, tanggal mulai, dan tanggal selesai wajib diisi", http.StatusBadRequest)
		return
	}

	startDate, err1 := time.Parse("2006-01-02", startStr)
	endDate, err2 := time.Parse("2006-01-02", endStr)
	if err1 != nil || err2 != nil || endDate.Before(startDate) {
		http.Error(w, "Format tanggal tidak valid atau tanggal selesai lebih awal dari mulai", http.StatusBadRequest)
		return
	}

	totalBudget := 0.0
	if budgetStr != "" {
		parsed, err := strconv.ParseFloat(budgetStr, 64)
		if err != nil || parsed < 0 {
			http.Error(w, "Nominal budget tidak valid", http.StatusBadRequest)
			return
		}
		totalBudget = parsed
	}

	tx, err := h.deps.DB.Begin()
	if err != nil {
		http.Error(w, "Gagal memulai transaksi database", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		UPDATE trips
		SET title = ?, destination_city = ?, country_code = ?, base_currency = ?, start_date = ?, end_date = ?
		WHERE id = ?
	`, title, city, country, currency, startStr, endStr, tripID)
	if err != nil {
		http.Error(w, "Gagal mengupdate trip", http.StatusInternalServerError)
		return
	}

	var budgetID int
	err = tx.QueryRow("SELECT id FROM budgets WHERE trip_id = ? LIMIT 1", tripID).Scan(&budgetID)
	if err == sql.ErrNoRows {
		_, err = tx.Exec(
			"INSERT INTO budgets (trip_id, total_budget, currency) VALUES (?, ?, ?)",
			tripID, totalBudget, currency,
		)
	} else if err == nil {
		_, err = tx.Exec(
			"UPDATE budgets SET total_budget = ?, currency = ? WHERE id = ?",
			totalBudget, currency, budgetID,
		)
	}
	if err != nil {
		http.Error(w, "Gagal mengupdate budget trip", http.StatusInternalServerError)
		return
	}

	if err := tx.Commit(); err != nil {
		http.Error(w, "Gagal menyimpan perubahan trip", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handler) DeleteTripHandler(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tripID, err := strconv.Atoi(strings.TrimSpace(r.FormValue("id")))
	if err != nil || tripID <= 0 {
		http.Error(w, "ID trip tidak valid", http.StatusBadRequest)
		return
	}

	var createdBy int
	err = h.deps.DB.QueryRow("SELECT created_by FROM trips WHERE id = ?", tripID).Scan(&createdBy)
	if err == sql.ErrNoRows {
		http.Error(w, "Trip tidak ditemukan", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Gagal memeriksa trip", http.StatusInternalServerError)
		return
	}

	if !h.canManageTrip(s, createdBy) {
		http.Error(w, "403 - Anda tidak berhak menghapus trip ini", http.StatusForbidden)
		return
	}

	_, err = h.deps.DB.Exec("DELETE FROM trips WHERE id = ?", tripID)
	if err != nil {
		http.Error(w, "Gagal menghapus trip", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}