package servererrorlog

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultCapacity = 100

var ErrInvalid = errors.New("invalid server error log query")

type Entry struct {
	ID         string            `json:"id"`
	Level      string            `json:"level"`
	Message    string            `json:"message"`
	OccurredAt time.Time         `json:"occurred_at"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type Page struct {
	Items      []Entry `json:"items"`
	NextCursor string  `json:"next_cursor,omitempty"`
}

type Reader interface {
	List(context.Context, string, string, int) (Page, error)
}

type Store struct {
	mu       sync.RWMutex
	capacity int
	nextID   uint64
	entries  []Entry
}

func New(capacity int) *Store {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	return &Store{capacity: capacity, nextID: 1, entries: make([]Entry, 0, capacity)}
}

func (s *Store) append(entry Entry) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.ID = strconv.FormatUint(s.nextID, 10)
	s.nextID++
	if len(s.entries) < s.capacity {
		s.entries = append(s.entries, entry)
		return
	}
	copy(s.entries, s.entries[1:])
	s.entries[len(s.entries)-1] = entry
}

func (s *Store) List(_ context.Context, cursor, level string, limit int) (Page, error) {
	if s == nil || limit < 1 || limit > 100 {
		return Page{}, ErrInvalid
	}
	if cursor != "" {
		if len(cursor) > 20 || strings.Trim(cursor, "0123456789") != "" {
			return Page{}, ErrInvalid
		}
		value, err := strconv.ParseUint(cursor, 10, 64)
		if err != nil || value == 0 {
			return Page{}, ErrInvalid
		}
	}
	level = strings.ToLower(strings.TrimSpace(level))
	if level != "" && level != "error" {
		return Page{}, ErrInvalid
	}

	s.mu.RLock()
	entries := append([]Entry(nil), s.entries...)
	s.mu.RUnlock()

	page := Page{Items: make([]Entry, 0, limit)}
	var before uint64
	if cursor != "" {
		before, _ = strconv.ParseUint(cursor, 10, 64)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		entryID, _ := strconv.ParseUint(entries[i].ID, 10, 64)
		if before != 0 && entryID >= before {
			continue
		}
		if level != "" && strings.ToLower(entries[i].Level) != level {
			continue
		}
		page.Items = append(page.Items, entries[i])
		if len(page.Items) < limit {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			candidateID, _ := strconv.ParseUint(entries[j].ID, 10, 64)
			if before != 0 && candidateID >= before {
				continue
			}
			if level == "" || strings.ToLower(entries[j].Level) == level {
				page.NextCursor = entries[i].ID
				return page, nil
			}
		}
		return page, nil
	}
	return page, nil
}
