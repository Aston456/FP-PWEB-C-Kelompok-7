package finance

import (
	"context"
	"database/sql"
	"errors"
)

// Repository: akses data pengeluaran dan anggaran.
// Semua query memakai placeholder (?) — jangan pernah menggabung string SQL.
// Setiap query pengeluaran/anggaran selalu menyertakan trip_id agar tidak bisa mengakses trip lain.
type Repository interface {
	// ErrNotMember jika trip tidak ada atau user tidak berhak atas trip tersebut.
	GetMemberRole(ctx context.Context, tripID, userID int64) (Role, error)
	ListExpenses(ctx context.Context, tripID int64, limit int) ([]Expense, error)
	GetExpenseCreator(ctx context.Context, tripID, expenseID int64) (int64, error)
	CreateExpense(ctx context.Context, e Expense) (int64, error)
	DeleteExpense(ctx context.Context, tripID, expenseID int64) error
	GetExpense(ctx context.Context, tripID, expenseID int64) (Expense, error)
	UpdateExpense(ctx context.Context, e Expense) error

	ListBudgets(ctx context.Context, tripID int64) ([]Budget, error)
	UpsertBudget(ctx context.Context, b Budget) (int64, error)
	DeleteBudget(ctx context.Context, tripID, budgetID int64) error
	SpentByCategory(ctx context.Context, tripID int64) ([]SpentRow, error)
}

// SQLRepository memakai MySQL/MariaDB (XAMPP) dan tabel yang SUDAH ADA di aplikasi:
//
//	trips(id, created_by, ...)                    -> hak akses: pembuat trip
//	users(id, role, ...)                          -> role 'admin' boleh mengakses semua trip
//	budgets(id, trip_id, total_budget, currency)  -> anggaran total trip (dipakai dashboard)
//
// Tabel baru (lihat schema.sql): expenses dan category_budgets.
type SQLRepository struct {
	DB *sql.DB
}

func NewSQLRepository(db *sql.DB) *SQLRepository { return &SQLRepository{DB: db} }

// GetMemberRole: pembuat trip dan admin dianggap owner. Selain itu ErrNotMember
// (termasuk jika trip tidak ada), sama dengan aturan canManageTrip di core.
func (r *SQLRepository) GetMemberRole(ctx context.Context, tripID, userID int64) (Role, error) {
	var createdBy int64
	var userRole string
	err := r.DB.QueryRowContext(ctx,
		`SELECT t.created_by, u.role
		   FROM trips t
		   JOIN users u ON u.id = ?
		  WHERE t.id = ?`, userID, tripID).Scan(&createdBy, &userRole)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotMember
	}
	if err != nil {
		return "", err
	}
	if createdBy == userID || userRole == "admin" {
		return RoleOwner, nil
	}
	return "", ErrNotMember
}

// ---------- Pengeluaran ----------

func (r *SQLRepository) ListExpenses(ctx context.Context, tripID int64, limit int) ([]Expense, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT id, trip_id, created_by, description, amount, currency, category, spent_at
		   FROM expenses
		  WHERE trip_id = ?
		  ORDER BY spent_at DESC, id DESC
		  LIMIT ?`, tripID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Expense{}
	for rows.Next() {
		var e Expense
		if err := rows.Scan(&e.ID, &e.TripID, &e.CreatedBy, &e.Description,
			&e.Amount, &e.Currency, &e.Category, &e.SpentAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *SQLRepository) GetExpenseCreator(ctx context.Context, tripID, expenseID int64) (int64, error) {
	var creator int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT created_by FROM expenses WHERE id = ? AND trip_id = ?`,
		expenseID, tripID).Scan(&creator)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return creator, err
}

func (r *SQLRepository) CreateExpense(ctx context.Context, e Expense) (int64, error) {
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO expenses (trip_id, created_by, description, amount, currency, category, spent_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.TripID, e.CreatedBy, e.Description, e.Amount, e.Currency, e.Category, e.SpentAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *SQLRepository) DeleteExpense(ctx context.Context, tripID, expenseID int64) error {
	res, err := r.DB.ExecContext(ctx,
		`DELETE FROM expenses WHERE id = ? AND trip_id = ?`, expenseID, tripID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *SQLRepository) GetExpense(ctx context.Context, tripID, expenseID int64) (Expense, error) {
	var e Expense
	err := r.DB.QueryRowContext(ctx,
		`SELECT id, trip_id, created_by, description, amount, currency, category, spent_at
		   FROM expenses WHERE id = ? AND trip_id = ?`, expenseID, tripID).
		Scan(&e.ID, &e.TripID, &e.CreatedBy, &e.Description, &e.Amount, &e.Currency, &e.Category, &e.SpentAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Expense{}, ErrNotFound
	}
	return e, err
}

// UpdateExpense tidak menyentuh created_by dan selalu dibatasi trip_id.
func (r *SQLRepository) UpdateExpense(ctx context.Context, e Expense) error {
	// RowsAffected pada MySQL bernilai 0 jika data tidak berubah, jadi
	// keberadaan baris dicek lebih dulu agar "tidak berubah" tidak dianggap "tidak ada".
	if _, err := r.GetExpenseCreator(ctx, e.TripID, e.ID); err != nil {
		return err
	}
	_, err := r.DB.ExecContext(ctx,
		`UPDATE expenses
		    SET description = ?, amount = ?, currency = ?, category = ?, spent_at = ?
		  WHERE id = ? AND trip_id = ?`,
		e.Description, e.Amount, e.Currency, e.Category, e.SpentAt, e.ID, e.TripID)
	return err
}

// ---------- Anggaran ----------

// ListBudgets menggabungkan anggaran total (tabel budgets milik tim, ID dikembalikan 0)
// dengan anggaran per kategori (tabel category_budgets).
func (r *SQLRepository) ListBudgets(ctx context.Context, tripID int64) ([]Budget, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT 0, trip_id, 'total', CAST(ROUND(total_budget) AS SIGNED), currency, 0
		   FROM budgets
		  WHERE trip_id = ? AND total_budget > 0
		 UNION ALL
		 SELECT id, trip_id, category, amount, currency, created_by
		   FROM category_budgets
		  WHERE trip_id = ?
		  ORDER BY 3`, tripID, tripID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Budget{}
	for rows.Next() {
		var b Budget
		if err := rows.Scan(&b.ID, &b.TripID, &b.Category, &b.Amount, &b.Currency, &b.CreatedBy); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpsertBudget: kategori "total" memperbarui tabel budgets milik tim (ID hasil = 0);
// kategori lain disimpan di category_budgets (satu per trip per kategori).
func (r *SQLRepository) UpsertBudget(ctx context.Context, b Budget) (int64, error) {
	if b.Category == BudgetTotal {
		return 0, r.upsertTotal(ctx, b)
	}
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO category_budgets (trip_id, category, amount, currency, created_by)
		 VALUES (?, ?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE
		   id = LAST_INSERT_ID(id), amount = VALUES(amount), currency = VALUES(currency)`,
		b.TripID, b.Category, b.Amount, b.Currency, b.CreatedBy)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *SQLRepository) upsertTotal(ctx context.Context, b Budget) error {
	var id int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT id FROM budgets WHERE trip_id = ? LIMIT 1`, b.TripID).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = r.DB.ExecContext(ctx,
			`INSERT INTO budgets (trip_id, total_budget, currency) VALUES (?, ?, ?)`,
			b.TripID, b.Amount, b.Currency)
	case err == nil:
		_, err = r.DB.ExecContext(ctx,
			`UPDATE budgets SET total_budget = ?, currency = ? WHERE id = ?`,
			b.Amount, b.Currency, id)
	}
	return err
}

// DeleteBudget hanya untuk anggaran per kategori. Anggaran total bagian dari trip
// (diubah lewat form trip atau POST kategori "total"), jadi tidak bisa dihapus di sini.
func (r *SQLRepository) DeleteBudget(ctx context.Context, tripID, budgetID int64) error {
	res, err := r.DB.ExecContext(ctx,
		`DELETE FROM category_budgets WHERE id = ? AND trip_id = ?`, budgetID, tripID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *SQLRepository) SpentByCategory(ctx context.Context, tripID int64) ([]SpentRow, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT category, currency, COALESCE(SUM(amount), 0)
		   FROM expenses WHERE trip_id = ? GROUP BY category, currency`, tripID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SpentRow
	for rows.Next() {
		var s SpentRow
		if err := rows.Scan(&s.Category, &s.Currency, &s.Total); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
