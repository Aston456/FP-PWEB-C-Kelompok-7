package finance

import (
	"errors"
	"log"
	"net/http"
	"sort"
)

type PageUser struct {
	UserID int
	Name   string
	Role   string
	CSRF   string
}

type Renderer func(w http.ResponseWriter, name string, data any) error

type pageData struct {
	User         PageUser
	CSRF         string
	TripID       int64
	TripTitle    string
	BaseCurrency string
	IsOwner      bool
	Currencies   []string
}

func supportedCurrencies() []string {
	out := make([]string, 0, len(allowedCurrencies))
	for c := range allowedCurrencies {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request, u PageUser) {
	if h.Render == nil {
		http.Error(w, "Halaman pengeluaran belum dikonfigurasi", http.StatusInternalServerError)
		return
	}
	tripID, err := parseID(r.PathValue("tripID"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	role, err := h.Svc.MemberRole(r.Context(), tripID, int64(u.UserID))
	if errors.Is(err, ErrNotMember) {
		http.NotFound(w, r) // 404, bukan 403, agar keberadaan trip tidak bocor
		return
	}
	if err != nil {
		log.Printf("finance: page cek akses: %v", err)
		http.Error(w, "Gagal memeriksa akses trip", http.StatusInternalServerError)
		return
	}

	title, base, err := h.Svc.TripSummary(r.Context(), tripID)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("finance: page ringkasan trip: %v", err)
		http.Error(w, "Gagal memuat trip", http.StatusInternalServerError)
		return
	}

	data := pageData{
		User:         u,
		CSRF:         u.CSRF,
		TripID:       tripID,
		TripTitle:    title,
		BaseCurrency: base,
		IsOwner:      role == RoleOwner,
		Currencies:   supportedCurrencies(),
	}
	if err := h.Render(w, "expenses.html", data); err != nil {
		log.Printf("finance: page render: %v", err)
		http.Error(w, "Gagal menampilkan halaman pengeluaran", http.StatusInternalServerError)
	}
}
