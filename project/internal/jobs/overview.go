package jobs

import (
	"context"
	"strings"
	"time"
	_ "time/tzdata" // Keep timezone support on hosts without the system database.

	"ai-drama-studio-server/internal/businesstime"
)

type Overview struct {
	Days []OverviewDay `json:"days"`
}

type OverviewDay struct {
	Date           string `json:"date"`
	Text           int64  `json:"text"`
	Image          int64  `json:"image"`
	Video          int64  `json:"video"`
	ChargedPoints  string `json:"charged_points"`
	RefundedPoints string `json:"refunded_points"`
	NetPoints      string `json:"net_points"`
}

func (s *Service) UserOverview(ctx context.Context, owner string, days int, timezone string) (Overview, error) {
	return s.userOverviewAt(ctx, owner, days, timezone, time.Now())
}

func (s *Service) userOverviewAt(ctx context.Context, owner string, days int, timezone string, now time.Time) (Overview, error) {
	if !s.Available() || !validID(owner) || (days != 7 && days != 30) {
		return Overview{}, ErrInvalid
	}
	if timezone == "" {
		timezone = businesstime.ZoneName
	}
	if timezone == "Local" || strings.HasPrefix(timezone, "posix/") || strings.HasPrefix(timezone, "right/") || len(timezone) > 128 {
		return Overview{}, ErrInvalid
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return Overview{}, ErrInvalid
	}
	year, month, day := now.In(location).Date()
	// UTC is only used to do arithmetic on date labels, independent of local
	// offset transitions. PostgreSQL buckets the actual timestamps in the zone.
	firstDate := time.Date(year, month, day, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1-days)
	return (readRepository{q: s.reader()}).overview(ctx, owner, days, firstDate, timezone, now)
}
