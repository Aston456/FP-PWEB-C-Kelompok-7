package itinerary

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"voyago/internal/core"
)

type Deps struct {
	DB  *sql.DB
	Tpl func(w http.ResponseWriter, name string, data any) error
}

type Handler struct {
	deps *Deps
}

func NewHandler(deps *Deps) *Handler {
	return &Handler{deps: deps}
}

type TripSummary struct {
	ID              int
	Title           string
	DestinationCity string
	CountryCode     string
	StartDate       string
	EndDate         string
	CreatedBy       int
}

type ItineraryItem struct {
	ID              int    `json:"id"`
	TripID          int    `json:"trip_id"`
	DestinationName string `json:"destination_name"`
	VisitDate       string `json:"visit_date"`
	Notes           string `json:"notes"`
}

func canManage(s core.SessionInfo, createdBy int) bool {
	return s.Role == "admin" || s.UserID == createdBy
}

func validateVisitDate(startStr, endStr, visitStr string) error {
	vd, err := time.Parse("2006-01-02", visitStr)
	if err != nil {
		return fmt.Errorf("format visit_date harus YYYY-MM-DD")
	}
	if startStr != "" {
		if sd, err := time.Parse("2006-01-02", startStr); err == nil && vd.Before(sd) {
			return fmt.Errorf("visit_date di luar rentang tanggal trip (%s s/d %s)", startStr, endStr)
		}
	}
	if endStr != "" {
		if ed, err := time.Parse("2006-01-02", endStr); err == nil && vd.After(ed) {
			return fmt.Errorf("visit_date di luar rentang tanggal trip (%s s/d %s)", startStr, endStr)
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (h *Handler) loadTrip(tripID int) (TripSummary, error) {
	var t TripSummary
	err := h.deps.DB.QueryRow(`
		SELECT id, title, destination_city, country_code,
		       DATE_FORMAT(start_date, '%Y-%m-%d'),
		       DATE_FORMAT(end_date, '%Y-%m-%d'),
		       created_by
		FROM trips
		WHERE id = ?
	`, tripID).Scan(&t.ID, &t.Title, &t.DestinationCity, &t.CountryCode, &t.StartDate, &t.EndDate, &t.CreatedBy)
	return t, err
}

func (h *Handler) PageHandler(w http.ResponseWriter, r *http.Request, s core.SessionInfo) {
	tripID, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("trip_id")))
	if err != nil || tripID <= 0 {
		http.Error(w, "trip_id tidak valid", http.StatusBadRequest)
		return
	}

	trip, err := h.loadTrip(tripID)
	if err == sql.ErrNoRows {
		http.Error(w, "Trip tidak ditemukan", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "Gagal memuat trip", http.StatusInternalServerError)
		return
	}

	rows, err := h.deps.DB.Query(`
		SELECT id, trip_id, destination_name, DATE_FORMAT(visit_date, '%Y-%m-%d'), notes
		FROM itineraries
		WHERE trip_id = ?
		ORDER BY visit_date ASC, id ASC
	`, tripID)
	if err != nil {
		http.Error(w, "Gagal memuat jadwal destinasi", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var items []ItineraryItem
	for rows.Next() {
		var it ItineraryItem
		if err := rows.Scan(&it.ID, &it.TripID, &it.DestinationName, &it.VisitDate, &it.Notes); err == nil {
			items = append(items, it)
		}
	}

	weather, _ := FetchWeather(trip.DestinationCity, trip.CountryCode)

	_ = h.deps.Tpl(w, "itinerary.html", map[string]any{
		"User":      s,
		"CSRF":      s.CSRF,
		"Trip":      trip,
		"Items":     items,
		"Weather":   weather,
		"Forecast":   weather.Forecast,
		"CanManage": canManage(s, trip.CreatedBy),
		"Error":     "",
	})
}

func (h *Handler) APIWeatherHandler(w http.ResponseWriter, r *http.Request, s core.SessionInfo) {
	_ = s
	city := strings.TrimSpace(r.URL.Query().Get("city"))
	country := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("country")))

	if city == "" {
		tripIDStr := strings.TrimSpace(r.URL.Query().Get("trip_id"))
		if tripIDStr != "" {
			tripID, err := strconv.Atoi(tripIDStr)
			if err != nil || tripID <= 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "trip_id tidak valid"})
				return
			}
			trip, err := h.loadTrip(tripID)
			if err == sql.ErrNoRows {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "trip tidak ditemukan"})
				return
			} else if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memuat data trip"})
				return
			}
			city = trip.DestinationCity
			if country == "" {
				country = trip.CountryCode
			}
		}
	}

	if city == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "parameter city atau trip_id wajib diisi"})
		return
	}

	res, err := FetchWeather(city, country)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) APIListHandler(w http.ResponseWriter, r *http.Request, s core.SessionInfo) {
	_ = s
	tripID, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("trip_id")))
	if err != nil || tripID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "trip_id wajib diisi dan valid"})
		return
	}

	rows, err := h.deps.DB.Query(`
		SELECT id, trip_id, destination_name, DATE_FORMAT(visit_date, '%Y-%m-%d'), notes
		FROM itineraries
		WHERE trip_id = ?
		ORDER BY visit_date ASC, id ASC
	`, tripID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal mengambil data itinerary"})
		return
	}
	defer rows.Close()

	items := make([]ItineraryItem, 0)
	for rows.Next() {
		var it ItineraryItem
		if err := rows.Scan(&it.ID, &it.TripID, &it.DestinationName, &it.VisitDate, &it.Notes); err == nil {
			items = append(items, it)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"trip_id": tripID,
		"items":   items,
	})
}

func (h *Handler) APICreateHandler(w http.ResponseWriter, r *http.Request, s core.SessionInfo) {
	var req struct {
		TripID          int    `json:"trip_id"`
		DestinationName string `json:"destination_name"`
		VisitDate       string `json:"visit_date"`
		Notes           string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}

	req.DestinationName = strings.TrimSpace(req.DestinationName)
	req.VisitDate = strings.TrimSpace(req.VisitDate)
	req.Notes = strings.TrimSpace(req.Notes)

	if req.TripID <= 0 || req.DestinationName == "" || req.VisitDate == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "trip_id, destination_name, dan visit_date wajib diisi"})
		return
	}

	trip, err := h.loadTrip(req.TripID)
	if err == sql.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "trip tidak ditemukan"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memeriksa trip"})
		return
	}
	if !canManage(s, trip.CreatedBy) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "tidak berhak menambah jadwal pada trip ini"})
		return
	}
	if err := validateVisitDate(trip.StartDate, trip.EndDate, req.VisitDate); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	res, err := h.deps.DB.Exec(`
		INSERT INTO itineraries (trip_id, destination_name, visit_date, notes)
		VALUES (?, ?, ?, ?)
	`, req.TripID, req.DestinationName, req.VisitDate, req.Notes)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menyimpan jadwal"})
		return
	}

	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, ItineraryItem{
		ID:              int(id),
		TripID:          req.TripID,
		DestinationName: req.DestinationName,
		VisitDate:       req.VisitDate,
		Notes:           req.Notes,
	})
}

func (h *Handler) APIUpdateHandler(w http.ResponseWriter, r *http.Request, s core.SessionInfo) {
	id, err := strconv.Atoi(strings.TrimSpace(r.PathValue("id")))
	if err != nil || id <= 0 {
		id, err = strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("id")))
	}
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id itinerary tidak valid"})
		return
	}

	var req struct {
		DestinationName string `json:"destination_name"`
		VisitDate       string `json:"visit_date"`
		Notes           string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}

	req.DestinationName = strings.TrimSpace(req.DestinationName)
	req.VisitDate = strings.TrimSpace(req.VisitDate)
	req.Notes = strings.TrimSpace(req.Notes)

	if req.DestinationName == "" || req.VisitDate == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "destination_name dan visit_date wajib diisi"})
		return
	}

	var tripID, createdBy int
	var startDate, endDate string
	err = h.deps.DB.QueryRow(`
		SELECT i.trip_id, t.created_by,
		       DATE_FORMAT(t.start_date, '%Y-%m-%d'),
		       DATE_FORMAT(t.end_date, '%Y-%m-%d')
		FROM itineraries i
		JOIN trips t ON i.trip_id = t.id
		WHERE i.id = ?
	`, id).Scan(&tripID, &createdBy, &startDate, &endDate)
	if err == sql.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "itinerary tidak ditemukan"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memeriksa itinerary"})
		return
	}
	if !canManage(s, createdBy) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "tidak berhak mengubah itinerary ini"})
		return
	}
	if err := validateVisitDate(startDate, endDate, req.VisitDate); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	_, err = h.deps.DB.Exec(`
		UPDATE itineraries
		SET destination_name = ?, visit_date = ?, notes = ?
		WHERE id = ?
	`, req.DestinationName, req.VisitDate, req.Notes, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal mengupdate itinerary"})
		return
	}

	writeJSON(w, http.StatusOK, ItineraryItem{
		ID:              id,
		TripID:          tripID,
		DestinationName: req.DestinationName,
		VisitDate:       req.VisitDate,
		Notes:           req.Notes,
	})
}

func (h *Handler) APIDeleteHandler(w http.ResponseWriter, r *http.Request, s core.SessionInfo) {
	id, err := strconv.Atoi(strings.TrimSpace(r.PathValue("id")))
	if err != nil || id <= 0 {
		id, err = strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("id")))
	}
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id itinerary tidak valid"})
		return
	}

	var createdBy int
	err = h.deps.DB.QueryRow(`
		SELECT t.created_by
		FROM itineraries i
		JOIN trips t ON i.trip_id = t.id
		WHERE i.id = ?
	`, id).Scan(&createdBy)
	if err == sql.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "itinerary tidak ditemukan"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memeriksa itinerary"})
		return
	}
	if !canManage(s, createdBy) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "tidak berhak menghapus itinerary ini"})
		return
	}

	_, err = h.deps.DB.Exec("DELETE FROM itineraries WHERE id = ?", id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menghapus itinerary"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"message": "itinerary dihapus",
		"id":      id,
	})
}