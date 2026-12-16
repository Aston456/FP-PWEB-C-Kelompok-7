package finance

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxBodyBytes = 16 << 10 // 16 KB cukup untuk satu pengeluaran

// Handler menerima fungsi UserID dari package main (currentSession),
// karena internal/finance tidak boleh meng-import package main.
type Handler struct {
	Svc     *Service
	UserID  func(*http.Request) (int64, bool)
	limiter *limiter
}

// Register memasang route. wrap diisi dari main.go (wajib login + CSRF).
// Urutan tiap route: wrap -> rate limit per user -> cek hak akses trip -> handler.
func (h *Handler) Register(mux *http.ServeMux, wrap func(http.Handler) http.Handler) {
	route := func(pattern string, fn memberFunc) {
		mux.Handle(pattern, wrap(h.limit(h.member(fn))))
	}
	route("GET /api/trips/{tripID}/expenses", h.list)
	route("POST /api/trips/{tripID}/expenses", h.create)
	route("PUT /api/trips/{tripID}/expenses/{expenseID}", h.update)
	route("DELETE /api/trips/{tripID}/expenses/{expenseID}", h.delete)

	route("GET /api/trips/{tripID}/budgets", h.listBudgets)
	route("POST /api/trips/{tripID}/budgets", h.saveBudget) // upsert per kategori
	route("DELETE /api/trips/{tripID}/budgets/{budgetID}", h.deleteBudget)

	// Kurs tidak terikat trip: cukup login (dan tetap kena rate limit).
	mux.Handle("GET /api/exchange-rate", wrap(h.limit(http.HandlerFunc(h.exchangeRate))))
}

// NewHandler: batas default 120 request per menit per user.
func NewHandler(svc *Service, userID func(*http.Request) (int64, bool)) *Handler {
	return &Handler{Svc: svc, UserID: userID, limiter: newLimiter(120, time.Minute)}
}

// ---------- Middleware keanggotaan ----------

type memberFunc func(w http.ResponseWriter, r *http.Request, tripID, userID int64, role Role)

// member memastikan user login dan anggota trip pada URL.
// Non-anggota mendapat 404 agar keberadaan trip tidak bocor.
func (h *Handler) member(next memberFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, ok := h.UserID(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "silakan login terlebih dahulu")
			return
		}
		tripID, err := parseID(r.PathValue("tripID"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "id trip tidak valid")
			return
		}
		role, err := h.Svc.MemberRole(r.Context(), tripID, userID)
		if err != nil {
			if errors.Is(err, ErrNotMember) {
				writeError(w, http.StatusNotFound, "trip tidak ditemukan")
				return
			}
			serverError(w, "cek anggota trip", err)
			return
		}
		next(w, r, tripID, userID, role)
	})
}

// ---------- Handler ----------

func (h *Handler) list(w http.ResponseWriter, r *http.Request, tripID, _ int64, _ Role) {
	items, err := h.Svc.List(r.Context(), tripID)
	if err != nil {
		serverError(w, "list pengeluaran", err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, tripID, userID int64, _ Role) {
	var in CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	e, err := h.Svc.Create(r.Context(), tripID, userID, in)
	if err != nil {
		var ve ValidationError
		if errors.As(err, &ve) {
			writeError(w, http.StatusUnprocessableEntity, ve.Msg)
			return
		}
		serverError(w, "simpan pengeluaran", err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, tripID, userID int64, role Role) {
	expenseID, err := parseID(r.PathValue("expenseID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pengeluaran tidak valid")
		return
	}
	switch err := h.Svc.Delete(r.Context(), tripID, userID, role, expenseID); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "pengeluaran tidak ditemukan")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "tidak punya izin menghapus pengeluaran ini")
	default:
		serverError(w, "hapus pengeluaran", err)
	}
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request, tripID, userID int64, role Role) {
	expenseID, err := parseID(r.PathValue("expenseID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "id pengeluaran tidak valid")
		return
	}
	var in CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	e, err := h.Svc.Update(r.Context(), tripID, userID, role, expenseID, in)
	if h.fail(w, "ubah pengeluaran", err) {
		return
	}
	writeJSON(w, http.StatusOK, e)
}

// exchangeRate: GET /api/exchange-rate?from=USD&to=IDR  ->  {"from":"USD","to":"IDR","rate":16250.5}
func (h *Handler) exchangeRate(w http.ResponseWriter, r *http.Request) {
	// Cek login juga di sini (tidak hanya mengandalkan wrap), seperti pada route trip.
	if _, ok := h.UserID(r); !ok {
		writeError(w, http.StatusUnauthorized, "silakan login terlebih dahulu")
		return
	}
	if h.Svc.Rates == nil {
		writeError(w, http.StatusServiceUnavailable, "layanan kurs belum diaktifkan")
		return
	}
	from := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("from")))
	to := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("to")))

	rate, err := h.Svc.Rates.Rate(r.Context(), from, to)
	var ve ValidationError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "rate": rate})
	case errors.As(err, &ve):
		writeError(w, http.StatusUnprocessableEntity, ve.Msg)
	default:
		log.Printf("finance: ambil kurs %s->%s: %v", from, to, err)
		writeError(w, http.StatusBadGateway, "layanan kurs sedang tidak tersedia")
	}
}

func (h *Handler) listBudgets(w http.ResponseWriter, r *http.Request, tripID, _ int64, _ Role) {
	items, err := h.Svc.ListBudgets(r.Context(), tripID)
	if h.fail(w, "list anggaran", err) {
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) saveBudget(w http.ResponseWriter, r *http.Request, tripID, userID int64, role Role) {
	var in BudgetInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "format permintaan tidak valid")
		return
	}
	b, err := h.Svc.SaveBudget(r.Context(), tripID, userID, role, in)
	if h.fail(w, "simpan anggaran", err) {
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (h *Handler) deleteBudget(w http.ResponseWriter, r *http.Request, tripID, _ int64, role Role) {
	budgetID, err := parseID(r.PathValue("budgetID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "id anggaran tidak valid")
		return
	}
	if h.fail(w, "hapus anggaran", h.Svc.DeleteBudget(r.Context(), tripID, role, budgetID)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fail memetakan error service ke respons HTTP; true jika error sudah ditangani.
func (h *Handler) fail(w http.ResponseWriter, op string, err error) bool {
	if err == nil {
		return false
	}
	var ve ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusUnprocessableEntity, ve.Msg)
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "data tidak ditemukan")
	case errors.Is(err, ErrForbidden):
		writeError(w, http.StatusForbidden, "tidak punya izin untuk aksi ini")
	default:
		serverError(w, op, err)
	}
	return true
}

// ---------- Helper ----------

func parseID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("id tidak valid")
	}
	return id, nil
}

// decodeJSON: wajib application/json, batasi ukuran body, tolak field asing & data berlebih.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("content-type harus application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("body berisi data tambahan")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Detail error teknis hanya di log server; klien menerima pesan generik.
func serverError(w http.ResponseWriter, op string, err error) {
	log.Printf("finance: %s: %v", op, err)
	writeError(w, http.StatusInternalServerError, "terjadi kesalahan")
}
