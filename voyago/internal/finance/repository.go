package finance

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type Repository interface {
	// ErrNotMember jika trip tidak ada atau user tidak berhak atas trip tersebut.
	GetMemberRole(ctx context.Context, tripID, userID int64) (Role, error)
	// ErrNotFound jika trip tidak ada.
	TripBaseCurrency(ctx context.Context, tripID int64) (string, error)
	TripTitle(ctx context.Context, tripID int64) (string, error)

	ListExpenses(ctx context.Context, tripID int64, limit int) ([]Expense, error)
	GetExpense(ctx context.Context, tripID, expenseID int64) (Expense, error) // ErrNotFound
	CreateExpense(ctx context.Context, e Expense) (int64, error)
	UpdateExpense(ctx context.Context, e Expense) error
	DeleteExpense(ctx context.Context, tripID, expenseID int64) error

	BudgetTotals(ctx context.Context, tripID int64) (currency string, total, spent Money, err error)
	SetTotalBudget(ctx context.Context, tripID int64, total Money) error
}

type SQLRepository struct {
	DB *sql.DB
}

func NewSQLRepository(db *sql.DB) *SQLRepository { return &SQLRepository{DB: db} }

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

func (r *SQLRepository) TripBaseCurrency(ctx context.Context, tripID int64) (string, error) {
	var cur string
	err := r.DB.QueryRowContext(ctx, `SELECT base_currency FROM trips WHERE id = ?`, tripID).Scan(&cur)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return strings.ToUpper(strings.TrimSpace(cur)), nil
}

func (r *SQLRepository) TripTitle(ctx context.Context, tripID int64) (string, error) {
	var title string
	err := r.DB.QueryRowContext(ctx, `SELECT title FROM trips WHERE id = ?`, tripID).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return title, err
}

// ---------- Pengeluaran ----------

const expenseColumns = `e.id, e.trip_id, e.user_id, COALESCE(u.name, ''), e.title,
	CAST(ROUND(e.amount * 100) AS SIGNED), e.currency,
	CAST(ROUND(e.converted_amount * 100) AS SIGNED),
	DATE_FORMAT(e.expense_date, '%Y-%m-%d')`

const expenseFrom = `expenses e LEFT JOIN users u ON u.id = e.user_id`

func scanExpense(sc interface{ Scan(...any) error }) (Expense, error) {
	var e Expense
	err := sc.Scan(&e.ID, &e.TripID, &e.UserID, &e.UserName, &e.Title, &e.Amount, &e.Currency,
		&e.ConvertedAmount, &e.ExpenseDate)
	return e, err
}

func (r *SQLRepository) ListExpenses(ctx context.Context, tripID int64, limit int) ([]Expense, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT `+expenseColumns+`
		   FROM `+expenseFrom+`
		  WHERE e.trip_id = ?
		  ORDER BY e.expense_date DESC, e.id DESC
		  LIMIT ?`, tripID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Expense{}
	for rows.Next() {
		e, err := scanExpense(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *SQLRepository) GetExpense(ctx context.Context, tripID, expenseID int64) (Expense, error) {
	e, err := scanExpense(r.DB.QueryRowContext(ctx,
		`SELECT `+expenseColumns+` FROM `+expenseFrom+` WHERE e.id = ? AND e.trip_id = ?`, expenseID, tripID))
	if errors.Is(err, sql.ErrNoRows) {
		return Expense{}, ErrNotFound
	}
	return e, err
}

func (r *SQLRepository) CreateExpense(ctx context.Context, e Expense) (int64, error) {
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO expenses (trip_id, user_id, title, amount, currency, converted_amount, expense_date)
		 VALUES (?, ?, ?, ? / 100, ?, ? / 100, ?)`,
		e.TripID, e.UserID, e.Title, int64(e.Amount), e.Currency, int64(e.ConvertedAmount), e.ExpenseDate)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *SQLRepository) UpdateExpense(ctx context.Context, e Expense) error {
	_, err := r.DB.ExecContext(ctx,
		`UPDATE expenses
		    SET title = ?, amount = ? / 100, currency = ?, converted_amount = ? / 100, expense_date = ?
		  WHERE id = ? AND trip_id = ?`,
		e.Title, int64(e.Amount), e.Currency, int64(e.ConvertedAmount), e.ExpenseDate, e.ID, e.TripID)
	return err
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

// ---------- Anggaran total ----------

// BudgetTotals mengembalikan mata uang dasar trip, anggaran total (0 jika belum ada baris
// di budgets), dan jumlah converted_amount seluruh pengeluaran trip.
func (r *SQLRepository) BudgetTotals(ctx context.Context, tripID int64) (string, Money, Money, error) {
	var cur string
	var total, spent Money
	err := r.DB.QueryRowContext(ctx,
		`SELECT t.base_currency,
		        CAST(ROUND(COALESCE((SELECT total_budget FROM budgets WHERE trip_id = t.id LIMIT 1), 0) * 100) AS SIGNED),
		        CAST(ROUND(COALESCE((SELECT SUM(converted_amount) FROM expenses WHERE trip_id = t.id), 0) * 100) AS SIGNED)
		   FROM trips t
		  WHERE t.id = ?`, tripID).Scan(&cur, &total, &spent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, 0, ErrNotFound
	}
	if err != nil {
		return "", 0, 0, err
	}
	return strings.ToUpper(strings.TrimSpace(cur)), total, spent, nil
}

func (r *SQLRepository) SetTotalBudget(ctx context.Context, tripID int64, total Money) error {
	var id int64
	err := r.DB.QueryRowContext(ctx,
		`SELECT id FROM budgets WHERE trip_id = ? LIMIT 1`, tripID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := r.DB.ExecContext(ctx,
			`INSERT INTO budgets (trip_id, total_budget, currency)
			 SELECT id, ? / 100, base_currency FROM trips WHERE id = ?`, int64(total), tripID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx,
		`UPDATE budgets SET total_budget = ? / 100 WHERE id = ?`, int64(total), id)
	return err
}
