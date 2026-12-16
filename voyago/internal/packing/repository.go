package packing

import (
	"context"
	"database/sql"
	"errors"
)

var ErrNotFound = errors.New("data tidak ditemukan")

type Repository struct{ db *sql.DB }

func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) IsTripCreator(ctx context.Context, tripID, userID int) (bool, error) {
	var exists int
	err := r.db.QueryRowContext(ctx,
		`SELECT 1 FROM trips WHERE id = ? AND created_by = ? LIMIT 1`, tripID, userID,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *Repository) TripExists(ctx context.Context, tripID int) (bool, error) {
    var exists int

    err := r.db.QueryRowContext(ctx,
        `SELECT 1 FROM trips WHERE id = ? LIMIT 1`,
        tripID,
    ).Scan(&exists)

    if errors.Is(err, sql.ErrNoRows) {
        return false, nil
    }

    return err == nil, err
}
func (r *Repository) TripInfo(ctx context.Context, tripID int) (TripInfo, error) {
	var t TripInfo
	err := r.db.QueryRowContext(ctx, `
		SELECT id, title, country_code, start_date, end_date, created_by
		FROM trips WHERE id = ?`, tripID,
	).Scan(&t.ID, &t.Title, &t.CountryCode, &t.StartDate, &t.EndDate, &t.CreatedBy)
	return t, err
}

func (r *Repository) List(ctx context.Context, tripID int) ([]Item, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT p.id, p.trip_id, p.assigned_to, COALESCE(u.name, ''),
		       p.item_name, p.category, p.qty, p.is_packed
		FROM packing_items p
		LEFT JOIN users u ON u.id = p.assigned_to
		WHERE p.trip_id = ? ORDER BY p.category, p.item_name`, tripID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Item, 0)
	for rows.Next() {
		var item Item
		if err := rows.Scan(&item.ID, &item.TripID, &item.AssignedTo, &item.AssigneeName,
			&item.ItemName, &item.Category, &item.Qty, &item.IsPacked); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *Repository) Create(ctx context.Context, item Item) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO packing_items (trip_id, assigned_to, item_name, category, qty)
		VALUES (?, ?, ?, ?, ?)`, item.TripID, item.AssignedTo, item.ItemName, item.Category, item.Qty)
	return err
}

func (r *Repository) Update(ctx context.Context, item Item) error {
	res, err := r.db.ExecContext(ctx, `
		UPDATE packing_items SET assigned_to = ?, item_name = ?, category = ?, qty = ?
		WHERE id = ? AND trip_id = ?`, item.AssignedTo, item.ItemName, item.Category,
		item.Qty, item.ID, item.TripID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists int
		err = r.db.QueryRowContext(ctx, `SELECT 1 FROM packing_items WHERE id = ? AND trip_id = ?`, item.ID, item.TripID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func (r *Repository) SetPacked(ctx context.Context, itemID, tripID int, packed bool) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE packing_items SET is_packed = ? WHERE id = ? AND trip_id = ?`, packed, itemID, tripID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var exists int
		err = r.db.QueryRowContext(ctx, `SELECT 1 FROM packing_items WHERE id = ? AND trip_id = ?`, itemID, tripID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func (r *Repository) Delete(ctx context.Context, itemID, tripID int) error {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM packing_items WHERE id = ? AND trip_id = ?`, itemID, tripID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *Repository) ListAssignees(ctx context.Context, creatorID int) ([]Assignee, error) {
	var a Assignee
	err := r.db.QueryRowContext(ctx, `SELECT id, name FROM users WHERE id = ?`, creatorID).Scan(&a.ID, &a.Name)
	if err != nil {
		return nil, err
	}
	return []Assignee{a}, nil
}
