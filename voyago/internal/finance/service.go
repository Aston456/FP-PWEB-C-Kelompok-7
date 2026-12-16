package finance

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------- Nominal uang ----------

// Money adalah nominal dalam sen (1/100 satuan mata uang), cocok dengan DECIMAL(15,2)
// di database. Di JSON berupa angka desimal biasa: masuk sebagai 150000 atau 15.5,
// keluar sebagai 150000.00 atau 15.50. Float tidak dipakai agar tidak ada selisih pembulatan.
type Money int64

var errBadMoney = errors.New("nominal tidak valid")

// parseMoney menerima "150000", "15.5", "15.50", "-3"; menolak lebih dari 2 desimal,
// notasi ilmiah (1e3), dan karakter lain.
func parseMoney(s string) (Money, error) {
	s = strings.TrimSpace(s)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(whole) > 14 || len(frac) > 2 {
		return 0, errBadMoney
	}
	for _, part := range []string{whole, frac} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, errBadMoney
			}
		}
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, errBadMoney
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	v := w*100 + f
	if neg {
		v = -v
	}
	return Money(v), nil
}

func (m Money) MarshalJSON() ([]byte, error) {
	v, sign := int64(m), ""
	if v < 0 {
		v, sign = -v, "-"
	}
	return []byte(fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)), nil
}

func (m *Money) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	v, err := parseMoney(strings.Trim(string(b), `"`))
	if err != nil {
		return err
	}
	*m = v
	return nil
}

// ---------- Model ----------

type Role string

const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

// Expense sesuai tabel expenses milik tim.
type Expense struct {
	ID              int64  `json:"id"`
	TripID          int64  `json:"trip_id"`
	UserID          int64  `json:"user_id"` // pencatat, selalu diisi server
	Title           string `json:"title"`
	Amount          Money  `json:"amount"`
	Currency        string `json:"currency"`
	ConvertedAmount Money  `json:"converted_amount"` // dalam mata uang dasar trip, dihitung server
	ExpenseDate     string `json:"expense_date"`     // YYYY-MM-DD
}

type CreateInput struct {
	Title       string `json:"title"`
	Amount      Money  `json:"amount"`
	Currency    string `json:"currency"`
	ExpenseDate string `json:"expense_date"` // YYYY-MM-DD
}

// BudgetSummary: anggaran total trip (tabel budgets) dibandingkan dengan
// jumlah converted_amount seluruh pengeluaran trip.
type BudgetSummary struct {
	TripID     int64  `json:"trip_id"`
	Currency   string `json:"currency"` // mata uang dasar trip
	Total      Money  `json:"total"`
	Spent      Money  `json:"spent"`
	Remaining  Money  `json:"remaining"` // bisa negatif jika melebihi anggaran
	OverBudget bool   `json:"over_budget"`
}

type BudgetInput struct {
	Total Money `json:"total"`
}

// ---------- Error ----------

var (
	ErrNotMember       = errors.New("bukan anggota trip")
	ErrNotFound        = errors.New("data tidak ditemukan")
	ErrForbidden       = errors.New("tidak punya izin")
	ErrRateUnavailable = errors.New("kurs mata uang belum tersedia")
)

// ValidationError aman ditampilkan ke klien.
type ValidationError struct{ Msg string }

func (e ValidationError) Error() string { return e.Msg }

func invalid(msg string) error { return ValidationError{Msg: msg} }

// ---------- Aturan validasi ----------

const (
	maxAmount     Money = 1_000_000_000_000 // 10 miliar satuan mata uang (dalam sen)
	maxTitle            = 150               // sesuai VARCHAR(150)
	maxFutureDays       = 1
	maxPastDays         = 365 * 5
	listLimit           = 500
)

// Whitelist: apa pun di luar daftar ini ditolak (juga melindungi URL permintaan ke API kurs).
var allowedCurrencies = map[string]bool{
	"IDR": true, "USD": true, "EUR": true, "JPY": true, "SGD": true, "MYR": true, "THB": true,
	"AUD": true, "CAD": true, "CHF": true, "CNY": true, "GBP": true, "HKD": true,
	"INR": true, "KRW": true, "NZD": true, "PHP": true,
}

// ---------- Service ----------

// RateProvider memberi kurs antar mata uang (diimplementasikan ExchangeClient).
type RateProvider interface {
	Rate(ctx context.Context, from, to string) (float64, error)
}

type Service struct {
	Repo  Repository
	Now   func() time.Time
	Rates RateProvider // wajib agar pengeluaran bermata uang selain mata uang dasar trip bisa dicatat
}

func NewService(repo Repository) *Service {
	return &Service{Repo: repo, Now: time.Now}
}

// MemberRole mengembalikan role user di trip, atau ErrNotMember.
func (s *Service) MemberRole(ctx context.Context, tripID, userID int64) (Role, error) {
	return s.Repo.GetMemberRole(ctx, tripID, userID)
}

func (s *Service) List(ctx context.Context, tripID int64) ([]Expense, error) {
	return s.Repo.ListExpenses(ctx, tripID, listLimit)
}

// Create memvalidasi input dan menghitung converted_amount ke mata uang dasar trip.
// TripID dan UserID SELALU dari server, bukan dari klien.
func (s *Service) Create(ctx context.Context, tripID, userID int64, in CreateInput) (Expense, error) {
	e, err := validate(in, s.Now())
	if err != nil {
		return Expense{}, err
	}
	conv, err := s.convertToBase(ctx, tripID, e.Amount, e.Currency)
	if err != nil {
		return Expense{}, err
	}
	e.TripID, e.UserID, e.ConvertedAmount = tripID, userID, conv

	id, err := s.Repo.CreateExpense(ctx, e)
	if err != nil {
		return Expense{}, err
	}
	e.ID = id
	return e, nil
}

// canModify: hanya pencatat pengeluaran atau owner trip. Pengeluaran dicari di dalam
// trip yang bersangkutan (mencegah IDOR: mengakses pengeluaran trip lain dengan menebak ID).
func (s *Service) canModify(ctx context.Context, tripID, userID int64, role Role, expenseID int64) (Expense, error) {
	old, err := s.Repo.GetExpense(ctx, tripID, expenseID)
	if err != nil {
		return Expense{}, err
	}
	if old.UserID != userID && role != RoleOwner {
		return Expense{}, ErrForbidden
	}
	return old, nil
}

// Update memakai validasi yang sama dengan Create. Jika nominal dan mata uang tidak
// berubah, kurs lama dipertahankan (tidak dihitung ulang dengan kurs hari ini).
func (s *Service) Update(ctx context.Context, tripID, userID int64, role Role, expenseID int64, in CreateInput) (Expense, error) {
	e, err := validate(in, s.Now())
	if err != nil {
		return Expense{}, err
	}
	old, err := s.canModify(ctx, tripID, userID, role, expenseID)
	if err != nil {
		return Expense{}, err
	}
	if e.Amount == old.Amount && e.Currency == old.Currency {
		e.ConvertedAmount = old.ConvertedAmount
	} else if e.ConvertedAmount, err = s.convertToBase(ctx, tripID, e.Amount, e.Currency); err != nil {
		return Expense{}, err
	}
	e.ID, e.TripID, e.UserID = expenseID, tripID, old.UserID // pencatat asli tidak berubah
	if err := s.Repo.UpdateExpense(ctx, e); err != nil {
		return Expense{}, err
	}
	return e, nil
}

func (s *Service) Delete(ctx context.Context, tripID, userID int64, role Role, expenseID int64) error {
	if _, err := s.canModify(ctx, tripID, userID, role, expenseID); err != nil {
		return err
	}
	return s.Repo.DeleteExpense(ctx, tripID, expenseID)
}

// convertToBase mengonversi nominal ke mata uang dasar trip.
func (s *Service) convertToBase(ctx context.Context, tripID int64, amount Money, currency string) (Money, error) {
	base, err := s.Repo.TripBaseCurrency(ctx, tripID)
	if err != nil {
		return 0, err
	}
	if base == currency {
		return amount, nil
	}
	if s.Rates == nil {
		return 0, ErrRateUnavailable
	}
	rate, err := s.Rates.Rate(ctx, currency, base)
	if err != nil {
		var ve ValidationError
		if errors.As(err, &ve) {
			return 0, invalid("mata uang dasar trip (" + base + ") belum didukung untuk konversi")
		}
		return 0, fmt.Errorf("%w: %v", ErrRateUnavailable, err)
	}
	return Money(math.Round(float64(amount) * rate)), nil
}

// ---------- Anggaran total trip ----------

func (s *Service) GetBudget(ctx context.Context, tripID int64) (BudgetSummary, error) {
	cur, total, spent, err := s.Repo.BudgetTotals(ctx, tripID)
	if err != nil {
		return BudgetSummary{}, err
	}
	return BudgetSummary{
		TripID:     tripID,
		Currency:   cur,
		Total:      total,
		Spent:      spent,
		Remaining:  total - spent,
		OverBudget: total > 0 && spent > total,
	}, nil
}

// SetBudget mengubah anggaran total trip (dalam mata uang dasar trip).
// Hanya owner trip yang boleh mengatur anggaran.
func (s *Service) SetBudget(ctx context.Context, tripID int64, role Role, in BudgetInput) (BudgetSummary, error) {
	if role != RoleOwner {
		return BudgetSummary{}, ErrForbidden
	}
	if in.Total < 0 || in.Total > maxAmount {
		return BudgetSummary{}, invalid("anggaran harus antara 0 dan batas maksimum")
	}
	if err := s.Repo.SetTotalBudget(ctx, tripID, in.Total); err != nil {
		return BudgetSummary{}, err
	}
	return s.GetBudget(ctx, tripID)
}

func validate(in CreateInput, now time.Time) (Expense, error) {
	title := sanitizeText(in.Title)
	if n := utf8.RuneCountInString(title); n == 0 || n > maxTitle {
		return Expense{}, invalid("judul wajib diisi, maksimal 150 karakter")
	}
	if in.Amount <= 0 || in.Amount > maxAmount {
		return Expense{}, invalid("nominal harus lebih dari 0 dan tidak melebihi batas")
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if !allowedCurrencies[cur] {
		return Expense{}, invalid("mata uang tidak didukung")
	}
	date, err := time.Parse("2006-01-02", strings.TrimSpace(in.ExpenseDate))
	if err != nil {
		return Expense{}, invalid("tanggal harus berformat YYYY-MM-DD")
	}
	if date.After(now.AddDate(0, 0, maxFutureDays)) || date.Before(now.AddDate(0, 0, -maxPastDays)) {
		return Expense{}, invalid("tanggal di luar rentang yang diizinkan")
	}
	return Expense{
		Title:       title,
		Amount:      in.Amount,
		Currency:    cur,
		ExpenseDate: date.Format("2006-01-02"),
	}, nil
}

// sanitizeText membuang karakter kontrol dan merapikan spasi.
// Escape HTML tetap dilakukan oleh html/template saat render.
func sanitizeText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
