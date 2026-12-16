package packing

import (
	"context"
	"fmt"
	"strings"
)

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

func (s *Service) CanAccess(ctx context.Context, tripID, userID int, role string) (bool, error) {
	if tripID <= 0 || userID <= 0 {
		return false, nil
	}
	if strings.EqualFold(strings.TrimSpace(role), "admin") {
        return s.repo.TripExists(ctx, tripID)
    }
	return s.repo.IsTripCreator(ctx, tripID, userID)
}
func (s *Service) TripInfo(ctx context.Context, tripID int) (TripInfo, error) {
	return s.repo.TripInfo(ctx, tripID)
}
func (s *Service) List(ctx context.Context, tripID int) ([]Item, error) {
	return s.repo.List(ctx, tripID)
}
func (s *Service) Assignees(ctx context.Context, creatorID int) ([]Assignee, error) {
	return s.repo.ListAssignees(ctx, creatorID)
}

func validateItem(item *Item) error {
	item.ItemName = strings.TrimSpace(item.ItemName)
	item.Category = strings.TrimSpace(item.Category)
	if item.Category == "" {
		item.Category = "Umum"
	}
	if len(item.ItemName) == 0 || len(item.ItemName) > 120 {
		return fmt.Errorf("nama barang wajib diisi dan maksimal 120 karakter")
	}
	if len(item.Category) > 60 {
		return fmt.Errorf("kategori maksimal 60 karakter")
	}
	if item.Qty < 1 || item.Qty > 999 {
		return fmt.Errorf("jumlah harus antara 1 sampai 999")
	}
	if item.AssignedTo != nil && *item.AssignedTo <= 0 {
		return fmt.Errorf("penanggung jawab tidak valid")
	}
	return nil
}
func (s *Service) Create(ctx context.Context, item Item, creatorID int) error {
	if item.AssignedTo != nil && *item.AssignedTo != creatorID {
		return fmt.Errorf("penanggung jawab harus pembuat trip")
	}
	if err := validateItem(&item); err != nil {
		return err
	}
	return s.repo.Create(ctx, item)
}
func (s *Service) Update(ctx context.Context, item Item, creatorID int) error {
	if item.ID <= 0 {
		return ErrNotFound
	}
	if item.AssignedTo != nil && *item.AssignedTo != creatorID {
		return fmt.Errorf("penanggung jawab harus pembuat trip")
	}
	if err := validateItem(&item); err != nil {
		return err
	}
	return s.repo.Update(ctx, item)
}
func (s *Service) SetPacked(ctx context.Context, itemID, tripID int, packed bool) error {
	if itemID <= 0 || tripID <= 0 {
		return ErrNotFound
	}
	return s.repo.SetPacked(ctx, itemID, tripID, packed)
}
func (s *Service) Delete(ctx context.Context, itemID, tripID int) error {
	if itemID <= 0 || tripID <= 0 {
		return ErrNotFound
	}
	return s.repo.Delete(ctx, itemID, tripID)
}
