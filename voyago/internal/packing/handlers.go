package packing

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

type SessionInfo struct {
	UserID           int
	Name, Role, CSRF string
}
type TemplateRenderer func(http.ResponseWriter, string, any) error

type Handler struct {
	service  *Service
	holidays *HolidayClient
	render   TemplateRenderer
}

func NewHandler(db *sql.DB, render TemplateRenderer) *Handler {
	return &Handler{service: NewService(NewRepository(db)), holidays: NewHolidayClient(), render: render}
}

type Item struct {
	ID           int
	TripID       int
	AssignedTo   *int
	AssigneeName string
	ItemName     string
	Category     string
	Qty          int
	IsPacked     bool
}
type TripInfo struct {
	ID                                     int
	Title, CountryCode, StartDate, EndDate string
}
type Assignee struct {
	ID   int
	Name string
}

type pageData struct {
	User        SessionInfo
	CSRF        string
	Trip        TripInfo
	Items       []Item
	Assignees   []Assignee
	Holidays    []Holiday
	PackedCount int
	TotalCount  int
	Progress    int
	Error       string
}

func (h *Handler) ServePacking(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, err := strconv.Atoi(r.PathValue("tripID"))
	if err != nil || tripID <= 0 {
		http.NotFound(w, r)
		return
	}
	allowed, err := h.service.CanAccess(r.Context(), tripID, s.UserID)
	if err != nil {
		http.Error(w, "Gagal memeriksa akses trip", http.StatusInternalServerError)
		return
	}
	if !allowed {
		http.Error(w, "Akses ditolak: hanya pembuat trip yang dapat membuka packing", http.StatusForbidden)
		return
	}
	trip, err := h.service.TripInfo(r.Context(), tripID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	items, err := h.service.List(r.Context(), tripID)
	if err != nil {
		http.Error(w, "Gagal memuat perlengkapan", http.StatusInternalServerError)
		return
	}
	assignees, err := h.service.Assignees(r.Context(), s.UserID)
	if err != nil {
		http.Error(w, "Gagal memuat pengguna", http.StatusInternalServerError)
		return
	}
	data := pageData{User: s, CSRF: s.CSRF, Trip: trip, Items: items, Assignees: assignees}
	for _, item := range items {
		data.TotalCount++
		if item.IsPacked {
			data.PackedCount++
		}
	}
	if data.TotalCount > 0 {
		data.Progress = data.PackedCount * 100 / data.TotalCount
	}
	if r.URL.Query().Get("holidays") == "1" {
		data.Holidays, err = h.holidays.PublicHolidays(r.Context(), trip.CountryCode, trip.StartDate, trip.EndDate)
		if err != nil {
			data.Error = "Data hari libur belum dapat dimuat: " + err.Error()
		}
	}
	if err := h.render(w, "packing.html", data); err != nil {
		http.Error(w, "Gagal menampilkan halaman packing", http.StatusInternalServerError)
	}
}

func (h *Handler) CreateItem(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.authorizeMutation(w, r, s)
	if !ok {
		return
	}
	qty, err := strconv.Atoi(r.FormValue("qty"))
	if err != nil {
		http.Error(w, "Jumlah tidak valid", http.StatusBadRequest)
		return
	}
	assigned, err := parseAssignee(r.FormValue("assigned_to"))
	if err != nil {
		http.Error(w, "Penanggung jawab tidak valid", http.StatusBadRequest)
		return
	}
	item := Item{TripID: tripID, AssignedTo: assigned, ItemName: r.FormValue("item_name"), Category: r.FormValue("category"), Qty: qty}
	if err := h.service.Create(r.Context(), item, s.UserID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, packingURL(tripID), http.StatusSeeOther)
}
func (h *Handler) UpdateItem(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.authorizeMutation(w, r, s)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("itemID"))
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	qty, err := strconv.Atoi(r.FormValue("qty"))
	if err != nil {
		http.Error(w, "Jumlah tidak valid", 400)
		return
	}
	assigned, err := parseAssignee(r.FormValue("assigned_to"))
	if err != nil {
		http.Error(w, "Penanggung jawab tidak valid", 400)
		return
	}
	item := Item{ID: id, TripID: tripID, AssignedTo: assigned, ItemName: r.FormValue("item_name"), Category: r.FormValue("category"), Qty: qty}
	if err := h.service.Update(r.Context(), item, s.UserID); err != nil {
		h.writeMutationError(w, err)
		return
	}
	http.Redirect(w, r, packingURL(tripID), http.StatusSeeOther)
}
func (h *Handler) TogglePacked(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.authorizeMutation(w, r, s)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("itemID"))
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	packed := r.FormValue("is_packed") == "1"
	if err := h.service.SetPacked(r.Context(), id, tripID, packed); err != nil {
		h.writeMutationError(w, err)
		return
	}
	http.Redirect(w, r, packingURL(tripID), http.StatusSeeOther)
}
func (h *Handler) DeleteItem(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.authorizeMutation(w, r, s)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("itemID"))
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := h.service.Delete(r.Context(), id, tripID); err != nil {
		h.writeMutationError(w, err)
		return
	}
	http.Redirect(w, r, packingURL(tripID), http.StatusSeeOther)
}
func (h *Handler) authorizeMutation(w http.ResponseWriter, r *http.Request, s SessionInfo) (int, bool) {
	tripID, err := strconv.Atoi(r.PathValue("tripID"))
	if err != nil || tripID <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	allowed, err := h.service.CanAccess(r.Context(), tripID, s.UserID)
	if err != nil {
		http.Error(w, "Gagal memeriksa akses trip", 500)
		return 0, false
	}
	if !allowed {
		http.Error(w, "Akses ditolak", http.StatusForbidden)
		return 0, false
	}
	return tripID, true
}
func (h *Handler) writeMutationError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "Perlengkapan tidak ditemukan", http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}
func parseAssignee(raw string) (*int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return nil, errors.New("invalid assignee")
	}
	return &id, nil
}
func packingURL(tripID int) string { return "/trips/" + strconv.Itoa(tripID) + "/packing" }

// APIList mengembalikan daftar perlengkapan untuk pemanggilan dari JavaScript/klien API.
func (h *Handler) APIList(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.apiAuthorize(w, r, s)
	if !ok {
		return
	}
	items, err := h.service.List(r.Context(), tripID)
	if err != nil {
		packingJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memuat perlengkapan"})
		return
	}
	packingJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) APICreate(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.apiAuthorize(w, r, s)
	if !ok {
		return
	}
	var req struct {
		ItemName   string `json:"item_name"`
		Category   string `json:"category"`
		Qty        int    `json:"qty"`
		AssignedTo *int   `json:"assigned_to"`
	}
	if err := decodePackingJSON(r, &req); err != nil {
		packingJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}
	item := Item{TripID: tripID, ItemName: req.ItemName, Category: req.Category, Qty: req.Qty, AssignedTo: req.AssignedTo}
	if err := h.service.Create(r.Context(), item, s.UserID); err != nil {
		packingJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	packingJSON(w, http.StatusCreated, map[string]string{"message": "perlengkapan berhasil ditambahkan"})
}

func (h *Handler) APIUpdate(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.apiAuthorize(w, r, s)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("itemID"))
	if err != nil || id <= 0 {
		packingJSON(w, http.StatusNotFound, map[string]string{"error": "perlengkapan tidak ditemukan"})
		return
	}
	var req struct {
		ItemName   string `json:"item_name"`
		Category   string `json:"category"`
		Qty        int    `json:"qty"`
		AssignedTo *int   `json:"assigned_to"`
	}
	if err := decodePackingJSON(r, &req); err != nil {
		packingJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}
	item := Item{ID: id, TripID: tripID, ItemName: req.ItemName, Category: req.Category, Qty: req.Qty, AssignedTo: req.AssignedTo}
	if err := h.service.Update(r.Context(), item, s.UserID); err != nil {
		h.apiMutationError(w, err)
		return
	}
	packingJSON(w, http.StatusOK, map[string]string{"message": "perlengkapan berhasil diperbarui"})
}

func (h *Handler) APITogglePacked(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.apiAuthorize(w, r, s)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("itemID"))
	if err != nil || id <= 0 {
		packingJSON(w, http.StatusNotFound, map[string]string{"error": "perlengkapan tidak ditemukan"})
		return
	}
	var req struct {
		IsPacked bool `json:"is_packed"`
	}
	if err := decodePackingJSON(r, &req); err != nil {
		packingJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}
	if err := h.service.SetPacked(r.Context(), id, tripID, req.IsPacked); err != nil {
		h.apiMutationError(w, err)
		return
	}
	packingJSON(w, http.StatusOK, map[string]string{"message": "status checklist berhasil diperbarui"})
}

func (h *Handler) APIDelete(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.apiAuthorize(w, r, s)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.PathValue("itemID"))
	if err != nil || id <= 0 {
		packingJSON(w, http.StatusNotFound, map[string]string{"error": "perlengkapan tidak ditemukan"})
		return
	}
	if err := h.service.Delete(r.Context(), id, tripID); err != nil {
		h.apiMutationError(w, err)
		return
	}
	packingJSON(w, http.StatusOK, map[string]string{"message": "perlengkapan berhasil dihapus"})
}

func (h *Handler) apiAuthorize(w http.ResponseWriter, r *http.Request, s SessionInfo) (int, bool) {
	tripID, err := strconv.Atoi(r.PathValue("tripID"))
	if err != nil || tripID <= 0 {
		packingJSON(w, http.StatusNotFound, map[string]string{"error": "trip tidak ditemukan"})
		return 0, false
	}
	allowed, err := h.service.CanAccess(r.Context(), tripID, s.UserID)
	if err != nil {
		packingJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal memeriksa akses trip"})
		return 0, false
	}
	if !allowed {
		packingJSON(w, http.StatusForbidden, map[string]string{"error": "akses ditolak: hanya pembuat trip yang dapat mengakses packing"})
		return 0, false
	}
	return tripID, true
}
func (h *Handler) apiMutationError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		packingJSON(w, http.StatusNotFound, map[string]string{"error": "perlengkapan tidak ditemukan"})
		return
	}
	packingJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}
func decodePackingJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("hanya satu objek JSON yang diperbolehkan")
	}
	return nil
}
func packingJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// APIHolidays menyediakan data hari libur nasional untuk rentang tanggal trip.
func (h *Handler) APIHolidays(w http.ResponseWriter, r *http.Request, s SessionInfo) {
	tripID, ok := h.apiAuthorize(w, r, s)
	if !ok {
		return
	}
	trip, err := h.service.TripInfo(r.Context(), tripID)
	if err != nil {
		packingJSON(w, http.StatusNotFound, map[string]string{"error": "trip tidak ditemukan"})
		return
	}
	holidays, err := h.holidays.PublicHolidays(r.Context(), trip.CountryCode, trip.StartDate, trip.EndDate)
	if err != nil {
		packingJSON(w, http.StatusBadGateway, map[string]string{"error": "data hari libur tidak tersedia"})
		return
	}
	packingJSON(w, http.StatusOK, map[string]any{"country_code": trip.CountryCode, "start_date": trip.StartDate, "end_date": trip.EndDate, "holidays": holidays})
}
