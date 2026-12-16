package finance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---------- Repository tiruan (di memori, tanpa database) ----------

type fakeRepo struct {
	roles    map[[2]int64]Role // {tripID, userID} -> role
	expenses map[int64]Expense
	budgets  map[int64]Budget
	nextID   int64
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		roles: map[[2]int64]Role{
			{1, 1}: RoleOwner,  // user 1 = owner trip 1
			{1, 2}: RoleMember, // user 2 = anggota trip 1
			{2, 3}: RoleOwner,  // user 3 = owner trip 2 (trip lain)
		},
		expenses: map[int64]Expense{},
		budgets:  map[int64]Budget{},
	}
}

func (f *fakeRepo) id() int64 { f.nextID++; return f.nextID }

func (f *fakeRepo) GetMemberRole(_ context.Context, tripID, userID int64) (Role, error) {
	if r, ok := f.roles[[2]int64{tripID, userID}]; ok {
		return r, nil
	}
	return "", ErrNotMember
}

func (f *fakeRepo) ListExpenses(_ context.Context, tripID int64, _ int) ([]Expense, error) {
	out := []Expense{}
	for _, e := range f.expenses {
		if e.TripID == tripID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeRepo) GetExpenseCreator(_ context.Context, tripID, expenseID int64) (int64, error) {
	e, ok := f.expenses[expenseID]
	if !ok || e.TripID != tripID {
		return 0, ErrNotFound
	}
	return e.CreatedBy, nil
}

func (f *fakeRepo) CreateExpense(_ context.Context, e Expense) (int64, error) {
	e.ID = f.id()
	f.expenses[e.ID] = e
	return e.ID, nil
}

func (f *fakeRepo) DeleteExpense(_ context.Context, tripID, expenseID int64) error {
	e, ok := f.expenses[expenseID]
	if !ok || e.TripID != tripID {
		return ErrNotFound
	}
	delete(f.expenses, expenseID)
	return nil
}

func (f *fakeRepo) GetExpense(_ context.Context, tripID, expenseID int64) (Expense, error) {
	e, ok := f.expenses[expenseID]
	if !ok || e.TripID != tripID {
		return Expense{}, ErrNotFound
	}
	return e, nil
}

func (f *fakeRepo) UpdateExpense(_ context.Context, e Expense) error {
	old, ok := f.expenses[e.ID]
	if !ok || old.TripID != e.TripID {
		return ErrNotFound
	}
	e.CreatedBy = old.CreatedBy
	f.expenses[e.ID] = e
	return nil
}

func (f *fakeRepo) ListBudgets(_ context.Context, tripID int64) ([]Budget, error) {
	out := []Budget{}
	for _, b := range f.budgets {
		if b.TripID == tripID {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeRepo) UpsertBudget(_ context.Context, b Budget) (int64, error) {
	for id, old := range f.budgets {
		if old.TripID == b.TripID && old.Category == b.Category {
			b.ID = id
			f.budgets[id] = b
			return id, nil
		}
	}
	b.ID = f.id()
	f.budgets[b.ID] = b
	return b.ID, nil
}

func (f *fakeRepo) DeleteBudget(_ context.Context, tripID, budgetID int64) error {
	b, ok := f.budgets[budgetID]
	if !ok || b.TripID != tripID {
		return ErrNotFound
	}
	delete(f.budgets, budgetID)
	return nil
}

func (f *fakeRepo) SpentByCategory(_ context.Context, tripID int64) ([]SpentRow, error) {
	type key struct{ cat, cur string }
	sum := map[key]int64{}
	for _, e := range f.expenses {
		if e.TripID == tripID {
			sum[key{e.Category, e.Currency}] += e.Amount
		}
	}
	var out []SpentRow
	for k, v := range sum {
		out = append(out, SpentRow{Category: k.cat, Currency: k.cur, Total: v})
	}
	return out, nil
}

func newTestService() (*Service, *fakeRepo) {
	repo := newFakeRepo()
	svc := NewService(repo)
	svc.Now = func() time.Time { return time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC) }
	return svc, repo
}

func validInput() CreateInput {
	return CreateInput{
		Description: "Tiket kereta",
		Amount:      150000,
		Currency:    "IDR",
		Category:    "transport",
		SpentAt:     "2026-12-12",
	}
}

// ---------- Validasi ----------

func TestValidate(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		mutate func(*CreateInput)
		ok     bool
	}{
		{"valid", func(in *CreateInput) {}, true},
		{"huruf kecil dinormalkan", func(in *CreateInput) { in.Currency = "idr"; in.Category = "TRANSPORT" }, true},
		{"nominal nol", func(in *CreateInput) { in.Amount = 0 }, false},
		{"nominal negatif", func(in *CreateInput) { in.Amount = -5000 }, false},
		{"nominal terlalu besar", func(in *CreateInput) { in.Amount = maxAmount + 1 }, false},
		{"deskripsi kosong", func(in *CreateInput) { in.Description = "   " }, false},
		{"deskripsi terlalu panjang", func(in *CreateInput) { in.Description = strings.Repeat("a", 201) }, false},
		{"mata uang tak dikenal", func(in *CreateInput) { in.Currency = "XXX" }, false},
		{"kategori tak dikenal", func(in *CreateInput) { in.Category = "judi" }, false},
		{"format tanggal salah", func(in *CreateInput) { in.SpentAt = "13-12-2026" }, false},
		{"tanggal terlalu jauh di depan", func(in *CreateInput) { in.SpentAt = "2027-06-01" }, false},
		{"tanggal terlalu lama", func(in *CreateInput) { in.SpentAt = "2010-01-01" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput()
			tc.mutate(&in)
			_, err := validate(in, now)
			if tc.ok && err != nil {
				t.Fatalf("seharusnya valid, error: %v", err)
			}
			if !tc.ok {
				var ve ValidationError
				if !errors.As(err, &ve) {
					t.Fatalf("seharusnya ValidationError, dapat: %v", err)
				}
			}
		})
	}
}

func TestSanitizeText(t *testing.T) {
	got := sanitizeText("  makan\x00 \n  siang\t di   warung ")
	if got != "makan siang di warung" {
		t.Fatalf("hasil sanitasi tidak sesuai: %q", got)
	}
}

// ---------- Service ----------

func TestCreateUsesServerIdentity(t *testing.T) {
	svc, _ := newTestService()
	e, err := svc.Create(context.Background(), 1, 2, validInput())
	if err != nil {
		t.Fatal(err)
	}
	if e.TripID != 1 || e.CreatedBy != 2 || e.ID == 0 {
		t.Fatalf("trip_id/created_by harus dari server: %+v", e)
	}
}

func TestDeleteAndUpdatePermissions(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	e, _ := svc.Create(ctx, 1, 2, validInput()) // dibuat user 2 (anggota)

	// anggota lain (bukan pembuat, bukan owner) tidak boleh
	svc.Repo.(*fakeRepo).roles[[2]int64{1, 4}] = RoleMember
	if err := svc.Delete(ctx, 1, 4, RoleMember, e.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("anggota lain seharusnya ditolak, dapat: %v", err)
	}
	if _, err := svc.Update(ctx, 1, 4, RoleMember, e.ID, validInput()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("update oleh anggota lain seharusnya ditolak, dapat: %v", err)
	}

	// pembuat boleh mengubah, dan created_by tidak berubah
	in := validInput()
	in.Amount = 200000
	upd, err := svc.Update(ctx, 1, 2, RoleMember, e.ID, in)
	if err != nil || upd.Amount != 200000 || upd.CreatedBy != 2 {
		t.Fatalf("update oleh pembuat gagal: %+v, %v", upd, err)
	}

	// IDOR: owner trip 2 tidak bisa menyentuh pengeluaran trip 1
	if err := svc.Delete(ctx, 2, 3, RoleOwner, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("akses lintas trip seharusnya ErrNotFound, dapat: %v", err)
	}

	// owner trip 1 boleh menghapus
	if err := svc.Delete(ctx, 1, 1, RoleOwner, e.ID); err != nil {
		t.Fatalf("owner seharusnya boleh menghapus: %v", err)
	}
}

func TestBudgetOwnerOnlyAndSpent(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()

	if _, err := svc.SaveBudget(ctx, 1, 2, RoleMember, BudgetInput{Category: "total", Amount: 1000000, Currency: "IDR"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("anggota biasa tidak boleh mengatur anggaran, dapat: %v", err)
	}
	if _, err := svc.SaveBudget(ctx, 1, 1, RoleOwner, BudgetInput{Category: "judi", Amount: 1, Currency: "IDR"}); err == nil {
		t.Fatal("kategori anggaran tidak valid seharusnya ditolak")
	}

	total, err := svc.SaveBudget(ctx, 1, 1, RoleOwner, BudgetInput{Category: "total", Amount: 1000000, Currency: "IDR"})
	if err != nil {
		t.Fatal(err)
	}
	// upsert: kategori sama -> id sama, nominal berubah
	again, _ := svc.SaveBudget(ctx, 1, 1, RoleOwner, BudgetInput{Category: "total", Amount: 2000000, Currency: "IDR"})
	if again.ID != total.ID {
		t.Fatal("upsert seharusnya memakai baris yang sama")
	}
	_, _ = svc.SaveBudget(ctx, 1, 1, RoleOwner, BudgetInput{Category: "transport", Amount: 300000, Currency: "IDR"})

	_, _ = svc.Create(ctx, 1, 2, validInput()) // transport IDR 150.000
	food := validInput()
	food.Category, food.Amount = "makanan", 50000
	_, _ = svc.Create(ctx, 1, 2, food)
	usd := validInput()
	usd.Currency, usd.Amount = "USD", 999 // mata uang beda: tidak ikut terhitung
	_, _ = svc.Create(ctx, 1, 2, usd)

	budgets, err := svc.ListBudgets(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	spent := map[string]int64{}
	for _, b := range budgets {
		spent[b.Category] = b.Spent
	}
	if spent["total"] != 200000 || spent["transport"] != 150000 {
		t.Fatalf("perhitungan spent salah: %+v", spent)
	}

	if err := svc.DeleteBudget(ctx, 1, RoleMember, total.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("anggota tidak boleh menghapus anggaran, dapat: %v", err)
	}
	if err := svc.DeleteBudget(ctx, 1, RoleOwner, total.ID); err != nil {
		t.Fatal(err)
	}
}

// ---------- HTTP (end-to-end tanpa database) ----------

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	svc, _ := newTestService()
	// Untuk tes, identitas diambil dari header X-User (di aplikasi asli: UserIDFromRequest).
	userID := func(r *http.Request) (int64, bool) {
		id, err := strconv.ParseInt(r.Header.Get("X-User"), 10, 64)
		return id, err == nil && id > 0
	}
	mux := http.NewServeMux()
	NewHandler(svc, userID).Register(mux, func(h http.Handler) http.Handler { return h })
	return mux
}

func do(h http.Handler, method, path, user, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("X-User", user)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPAccessControl(t *testing.T) {
	h := newTestServer(t)
	body := `{"description":"Makan malam","amount":75000,"currency":"IDR","category":"makanan","spent_at":"` +
		`2026-12-12"}` // tetap, sebab jam service di tes dikunci ke 13 Des 2026

	checks := []struct {
		name         string
		method, path string
		user, body   string
		want         int
	}{
		{"belum login", "GET", "/api/trips/1/expenses", "", "", http.StatusUnauthorized},
		{"bukan anggota trip -> 404", "GET", "/api/trips/1/expenses", "3", "", http.StatusNotFound},
		{"id trip ngawur", "GET", "/api/trips/abc/expenses", "1", "", http.StatusBadRequest},
		{"anggota boleh melihat", "GET", "/api/trips/1/expenses", "2", "", http.StatusOK},
		{"anggota boleh menambah", "POST", "/api/trips/1/expenses", "2", body, http.StatusCreated},
		{"field asing ditolak", "POST", "/api/trips/1/expenses", "2", `{"amount":1,"created_by":99}`, http.StatusBadRequest},
		{"nominal negatif ditolak", "POST", "/api/trips/1/expenses", "2", strings.Replace(body, "75000", "-1", 1), http.StatusUnprocessableEntity},
		{"anggota tidak boleh buat anggaran", "POST", "/api/trips/1/budgets", "2", `{"category":"total","amount":1000,"currency":"IDR"}`, http.StatusForbidden},
		{"owner boleh buat anggaran", "POST", "/api/trips/1/budgets", "1", `{"category":"total","amount":1000000,"currency":"IDR"}`, http.StatusOK},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			rec := do(h, c.method, c.path, c.user, c.body)
			if rec.Code != c.want {
				t.Fatalf("%s %s: status %d, mau %d, body: %s", c.method, c.path, rec.Code, c.want, rec.Body.String())
			}
		})
	}
}

func TestRateLimit(t *testing.T) {
	svc, _ := newTestService()
	userID := func(r *http.Request) (int64, bool) {
		id, err := strconv.ParseInt(r.Header.Get("X-User"), 10, 64)
		return id, err == nil && id > 0
	}
	h := NewHandler(svc, userID)
	h.limiter = newLimiter(3, time.Minute)
	mux := http.NewServeMux()
	h.Register(mux, func(next http.Handler) http.Handler { return next })

	for i := 1; i <= 3; i++ {
		if rec := do(mux, "GET", "/api/trips/1/expenses", "2", ""); rec.Code != http.StatusOK {
			t.Fatalf("request ke-%d seharusnya 200, dapat %d", i, rec.Code)
		}
	}
	rec := do(mux, "GET", "/api/trips/1/expenses", "2", "")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("request ke-4 seharusnya 429 + Retry-After, dapat %d", rec.Code)
	}
	// user lain tidak terpengaruh
	if rec := do(mux, "GET", "/api/trips/1/expenses", "1", ""); rec.Code != http.StatusOK {
		t.Fatalf("user lain seharusnya tetap 200, dapat %d", rec.Code)
	}
}
