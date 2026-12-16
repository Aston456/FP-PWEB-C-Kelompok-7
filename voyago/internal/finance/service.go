package finance

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------- Model ----------

type Role string

const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

type Expense struct {
	ID          int64     `json:"id"`
	TripID      int64     `json:"trip_id"`
	CreatedBy   int64     `json:"created_by"`
	Description string    `json:"description"`
	Amount      int64     `json:"amount"` // satuan terkecil (mis. rupiah), bukan float
	Currency    string    `json:"currency"`
	Category    string    `json:"category"`
	SpentAt     time.Time `json:"spent_at"`
}

type CreateInput struct {
	Description string `json:"description"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency"`
	Category    string `json:"category"`
	SpentAt     string `json:"spent_at"` // YYYY-MM-DD
}

// BudgetTotal adalah kategori khusus untuk anggaran keseluruhan trip.
const BudgetTotal = "total"

type Budget struct {
	// ID 0 = anggaran total trip (tabel budgets milik tim): tidak bisa dihapus lewat API.
	ID        int64  `json:"id"`
	TripID    int64  `json:"trip_id"`
	Category  string `json:"category"` // "total" atau salah satu kategori pengeluaran
	Amount    int64  `json:"amount"`   // satuan terkecil
	Currency  string `json:"currency"`
	CreatedBy int64  `json:"created_by"`
	// Spent dihitung server: total pengeluaran dengan mata uang yang sama.
	// Konversi antar mata uang menyusul lewat exchange_client.
	Spent int64 `json:"spent"`
}

type BudgetInput struct {
	Category string `json:"category"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// SpentRow adalah hasil agregasi pengeluaran per kategori dan mata uang.
type SpentRow struct {
	Category string
	Currency string
	Total    int64
}

// ---------- Error ----------

var (
	ErrNotMember = errors.New("bukan anggota trip")
	ErrNotFound  = errors.New("data tidak ditemukan")
	ErrForbidden = errors.New("tidak punya izin")
)

// ValidationError aman ditampilkan ke klien.
type ValidationError struct{ Msg string }

func (e ValidationError) Error() string { return e.Msg }

func invalid(msg string) error { return ValidationError{Msg: msg} }

// ---------- Aturan validasi ----------

const (
	maxAmount      = 1_000_000_000_000
	maxDescription = 200
	maxFutureDays  = 1
	maxPastDays    = 365 * 5
	listLimit      = 500
)

// Whitelist: apa pun di luar daftar ini ditolak.
var allowedCurrencies = map[string]bool{
	"IDR": true, "USD": true, "EUR": true, "JPY": true,
	"SGD": true, "MYR": true, "THB": true,
}

var allowedCategories = map[string]bool{
	"transport": true, "akomodasi": true, "makanan": true,
	"tiket": true, "belanja": true, "lainnya": true,
}

// ---------- Service ----------

type Service struct {
	Repo Repository
	Now  func() time.Time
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

// Create memvalidasi input. TripID dan CreatedBy SELALU dari server, bukan dari klien.
func (s *Service) Create(ctx context.Context, tripID, userID int64, in CreateInput) (Expense, error) {
	e, err := validate(in, s.Now())
	if err != nil {
		return Expense{}, err
	}
	e.TripID = tripID
	e.CreatedBy = userID

	id, err := s.Repo.CreateExpense(ctx, e)
	if err != nil {
		return Expense{}, err
	}
	e.ID = id
	return e, nil
}

// canModify: hanya pembuat pengeluaran atau owner trip.
// Pengeluaran dicari di dalam trip yang bersangkutan (mencegah IDOR).
func (s *Service) canModify(ctx context.Context, tripID, userID int64, role Role, expenseID int64) error {
	creator, err := s.Repo.GetExpenseCreator(ctx, tripID, expenseID)
	if err != nil {
		return err
	}
	if creator != userID && role != RoleOwner {
		return ErrForbidden
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, tripID, userID int64, role Role, expenseID int64) error {
	if err := s.canModify(ctx, tripID, userID, role, expenseID); err != nil {
		return err
	}
	return s.Repo.DeleteExpense(ctx, tripID, expenseID)
}

// Update memakai aturan validasi yang sama dengan Create.
// created_by tidak pernah berubah.
func (s *Service) Update(ctx context.Context, tripID, userID int64, role Role, expenseID int64, in CreateInput) (Expense, error) {
	e, err := validate(in, s.Now())
	if err != nil {
		return Expense{}, err
	}
	if err := s.canModify(ctx, tripID, userID, role, expenseID); err != nil {
		return Expense{}, err
	}
	e.ID = expenseID
	e.TripID = tripID
	if err := s.Repo.UpdateExpense(ctx, e); err != nil {
		return Expense{}, err
	}
	return s.Repo.GetExpense(ctx, tripID, expenseID)
}

// ---------- Anggaran (budget) ----------

// ListBudgets mengembalikan anggaran beserta pengeluaran yang sudah terpakai.
func (s *Service) ListBudgets(ctx context.Context, tripID int64) ([]Budget, error) {
	budgets, err := s.Repo.ListBudgets(ctx, tripID)
	if err != nil {
		return nil, err
	}
	rows, err := s.Repo.SpentByCategory(ctx, tripID)
	if err != nil {
		return nil, err
	}
	for i := range budgets {
		for _, r := range rows {
			if r.Currency != budgets[i].Currency {
				continue
			}
			if budgets[i].Category == BudgetTotal || budgets[i].Category == r.Category {
				budgets[i].Spent += r.Total
			}
		}
	}
	return budgets, nil
}

// SaveBudget membuat atau memperbarui anggaran (satu per kategori per trip).
// Hanya owner trip yang boleh mengatur anggaran.
func (s *Service) SaveBudget(ctx context.Context, tripID, userID int64, role Role, in BudgetInput) (Budget, error) {
	if role != RoleOwner {
		return Budget{}, ErrForbidden
	}
	b, err := validateBudget(in)
	if err != nil {
		return Budget{}, err
	}
	b.TripID = tripID
	b.CreatedBy = userID

	id, err := s.Repo.UpsertBudget(ctx, b)
	if err != nil {
		return Budget{}, err
	}
	b.ID = id
	return b, nil
}

func (s *Service) DeleteBudget(ctx context.Context, tripID int64, role Role, budgetID int64) error {
	if role != RoleOwner {
		return ErrForbidden
	}
	return s.Repo.DeleteBudget(ctx, tripID, budgetID)
}

func validateBudget(in BudgetInput) (Budget, error) {
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if cat != BudgetTotal && !allowedCategories[cat] {
		return Budget{}, invalid("kategori anggaran tidak valid")
	}
	if in.Amount <= 0 || in.Amount > maxAmount {
		return Budget{}, invalid("nominal anggaran harus lebih dari 0 dan tidak melebihi batas")
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if !allowedCurrencies[cur] {
		return Budget{}, invalid("mata uang tidak didukung")
	}
	return Budget{Category: cat, Amount: in.Amount, Currency: cur}, nil
}

func validate(in CreateInput, now time.Time) (Expense, error) {
	desc := sanitizeText(in.Description)
	if n := utf8.RuneCountInString(desc); n == 0 || n > maxDescription {
		return Expense{}, invalid("deskripsi wajib diisi, maksimal 200 karakter")
	}
	if in.Amount <= 0 || in.Amount > maxAmount {
		return Expense{}, invalid("nominal harus lebih dari 0 dan tidak melebihi batas")
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if !allowedCurrencies[cur] {
		return Expense{}, invalid("mata uang tidak didukung")
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if !allowedCategories[cat] {
		return Expense{}, invalid("kategori tidak valid")
	}
	spent, err := time.Parse("2006-01-02", strings.TrimSpace(in.SpentAt))
	if err != nil {
		return Expense{}, invalid("tanggal harus berformat YYYY-MM-DD")
	}
	if spent.After(now.AddDate(0, 0, maxFutureDays)) || spent.Before(now.AddDate(0, 0, -maxPastDays)) {
		return Expense{}, invalid("tanggal di luar rentang yang diizinkan")
	}
	return Expense{
		Description: desc,
		Amount:      in.Amount,
		Currency:    cur,
		Category:    cat,
		SpentAt:     spent,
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
