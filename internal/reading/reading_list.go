package reading

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/db"
)

// ReadingListItem represents a single entry in a user's ordered "read next" queue.
type ReadingListItem struct {
	Book     *catalog.Book `json:"book,omitempty"`
	BookID   uuid.UUID     `json:"book_id"`
	Position int32         `json:"position"`
	AddedAt  time.Time     `json:"added_at"`
}

// ReorderReadingListInput sets the new order of books in a user's reading list.
type ReorderReadingListInput struct {
	BookIDs []uuid.UUID `json:"book_ids"`
}

// ListReadingList returns the user's ordered reading queue, hydrating full Book records when available.
func (s *Service) ListReadingList(ctx context.Context, userID uuid.UUID) ([]ReadingListItem, error) {
	rows, err := s.queries.ListReadingList(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("reading: list reading list: %w", err)
	}

	items := make([]ReadingListItem, 0, len(rows))
	for _, r := range rows {
		item := ReadingListItem{
			BookID:   r.BookID,
			Position: r.Position,
			AddedAt:  r.AddedAt,
		}
		if s.books != nil {
			book, err := s.books.GetBook(ctx, r.BookID)
			if err != nil {
				if errors.Is(err, catalog.ErrNotFound) {
					continue
				}
				return nil, fmt.Errorf("reading: hydrate reading list book %s: %w", r.BookID, err)
			}
			item.Book = &book
		}
		items = append(items, item)
	}
	return items, nil
}

// AddToReadingList appends a book to the end of userID's reading queue (idempotent).
func (s *Service) AddToReadingList(ctx context.Context, userID, bookID uuid.UUID) (ReadingListItem, error) {
	row, err := s.queries.AddToReadingList(ctx, db.AddToReadingListParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return ReadingListItem{}, mapDBError("add to reading list", err)
	}

	item := ReadingListItem{
		BookID:   row.BookID,
		Position: row.Position,
		AddedAt:  row.AddedAt,
	}
	if s.books != nil {
		if book, err := s.books.GetBook(ctx, row.BookID); err == nil {
			item.Book = &book
		}
	}
	return item, nil
}

// RemoveFromReadingList removes a book from userID's reading queue.
func (s *Service) RemoveFromReadingList(ctx context.Context, userID, bookID uuid.UUID) error {
	rows, err := s.queries.RemoveFromReadingList(ctx, db.RemoveFromReadingListParams{
		UserID: userID,
		BookID: bookID,
	})
	if err != nil {
		return fmt.Errorf("reading: remove from reading list: %w", err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// ReorderReadingList atomically updates positions for the given book IDs in userID's reading queue.
func (s *Service) ReorderReadingList(ctx context.Context, userID uuid.UUID, bookIDs []uuid.UUID) ([]ReadingListItem, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading: begin reorder tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := db.New(tx)
	for i, bookID := range bookIDs {
		if err := q.UpdateReadingListPosition(ctx, db.UpdateReadingListPositionParams{
			UserID:   userID,
			BookID:   bookID,
			Position: int32(i),
		}); err != nil {
			return nil, fmt.Errorf("reading: update reading list position: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("reading: commit reorder tx: %w", err)
	}

	return s.ListReadingList(ctx, userID)
}
