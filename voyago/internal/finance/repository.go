package finance

import (
	"context"
	"database/sql"
	"errors"
)

// Repository: akses data pengeluaran.
// Semua query memakai placeholder (?) — jangan pernah menggabung string SQL.
// Setiap query pengeluaran selalu menyertakan trip_id agar tidak bisa mengakses trip lain.
type Repository interface {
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

// SQLRepository memakai MySQL/MariaDB (XAMPP). Skema lengkap ada di schema.sql.
// Skema yang diasumsikan (sesuaikan dengan db.go tim):
//
//	trip_members(trip_id BIGINT, user_id BIGINT, role TEXT, PRIMARY KEY(trip_id, user_id))
//	expenses(id BIGSERIAL PK, trip_id BIGINT, created_by BIGINT, description TEXT,
//	         amount BIGINT CHECK (amount > 0), currency TEXT, category TEXT, spent_at DATE)
//	budgets(id BIGSERIAL PK, trip_id BIGINT, category TEXT, amount BIGINT CHECK (amount > 0),
//	        currency TEXT, created_by BIGINT, UNIQUE (trip_id, category))
type SQLRepository struct {
	DB *sql.DB
}

func NewSQLRepository(db *sql.DB) *SQLRepository { return &SQLRepository{DB: db} }

func (r *SQLRepository) GetMemberRole(ctx context.Context, tripID, userID int64) (Role, error) {
	var role string
	err := r.DB.QueryRowContext(ctx,
		`SELECT role FROM trip_members WHERE trip_id = ? AND user_id = ?`,
		tripID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotMember
	}
	if err != nil {
		return "", err
	}
	return Role(role), nil
}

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
	res, err := r.DB.ExecContext(ctx,
		`UPDATE expenses
		    SET description = ?, amount = ?, currency = ?, category = ?, spent_at = ?
		  WHERE id = ? AND trip_id = ?`,
		e.Description, e.Amount, e.Currency, e.Category, e.SpentAt, e.ID, e.TripID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *SQLRepository) ListBudgets(ctx context.Context, tripID int64) ([]Budget, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT id, trip_id, category, amount, currency, created_by
		   FROM budgets WHERE trip_id = ? ORDER BY category`, tripID)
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

// UpsertBudget: satu anggaran per (trip, kategori); jika sudah ada, nominalnya diperbarui.
func (r *SQLRepository) UpsertBudget(ctx context.Context, b Budget) (int64, error) {
	// id = LAST_INSERT_ID(id) membuat LastInsertId() mengembalikan id baris yang di-update.
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO budgets (trip_id, category, amount, currency, created_by)
		 VALUES (?, ?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE
		   id = LAST_INSERT_ID(id), amount = VALUES(amount), currency = VALUES(currency)`,
		b.TripID, b.Category, b.Amount, b.Currency, b.CreatedBy)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *SQLRepository) DeleteBudget(ctx context.Context, tripID, budgetID int64) error {
	res, err := r.DB.ExecContext(ctx,
		`DELETE FROM budgets WHERE id = ? AND trip_id = ?`, budgetID, tripID)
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
