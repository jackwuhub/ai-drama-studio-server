// Package businesstime defines the calendar used for user-facing timestamps and reporting.
package businesstime

import "time"

const ZoneName = "Asia/Shanghai"

var location = time.FixedZone("UTC+8", 8*60*60)

func Format(value time.Time) string { return value.In(location).Format(time.DateTime) }

// Month returns the inclusive start and exclusive end of the UTC+8 calendar month.
func Month(at time.Time) (time.Time, time.Time) {
	year, month, _ := at.In(location).Date()
	start := time.Date(year, month, 1, 0, 0, 0, 0, location)
	return start, start.AddDate(0, 1, 0)
}
