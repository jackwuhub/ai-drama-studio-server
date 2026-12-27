package jobs

import (
	"context"
	"time"
)

// Compare raw timestamps for the owner/time indexes, then bucket in local
// dates. The conservative lower bound (UTC midnight minus one day) also
// includes the earlier instance of repeated local midnights. Joining only to
// the requested dates drops events in that small buffer. Aggregate the two
// sources separately so multiple jobs and ledger rows cannot multiply totals.
const userOverviewSQL = `WITH calendar AS (
  SELECT $3::date + offset_days AS day
  FROM generate_series(0, $2::integer - 1) AS series(offset_days)
), tasks AS (
  SELECT (j.created_at AT TIME ZONE $4::text)::date AS day,
    count(*) FILTER (WHERE j.capability='text') AS text_count,
    count(*) FILTER (WHERE j.capability IN ('image_generation','image_edit')) AS image_count,
    count(*) FILTER (WHERE j.capability='video_generation') AS video_count
  FROM public.generation_jobs j
  WHERE j.user_id=$1::uuid AND j.created_at >= (($3::date - 1)::timestamp AT TIME ZONE 'UTC') AND j.created_at <= $5::timestamptz
  GROUP BY 1
), postings AS (
  SELECT (l.occurred_at AT TIME ZONE $4::text)::date AS day, l.entry_type,
    l.delta_available + l.delta_reserved AS delta
  FROM public.wallet_ledger l
  WHERE l.user_id=$1::uuid AND l.occurred_at >= (($3::date - 1)::timestamp AT TIME ZONE 'UTC') AND l.occurred_at <= $5::timestamptz
    AND l.entry_type IN ('generation_charge','generation_refund','generation_statement_adjustment','generation_aicost_adjustment')
), points AS (
  SELECT day,
    COALESCE(sum(-delta) FILTER (WHERE entry_type IN ('generation_charge','generation_statement_adjustment','generation_aicost_adjustment') AND delta < 0), 0.000000) AS charged,
    COALESCE(sum(delta) FILTER (WHERE entry_type IN ('generation_refund','generation_statement_adjustment','generation_aicost_adjustment') AND delta > 0), 0.000000) AS refunded
  FROM postings GROUP BY day
)
SELECT to_char(calendar.day::timestamp, 'YYYY-MM-DD'), COALESCE(tasks.text_count, 0), COALESCE(tasks.image_count, 0), COALESCE(tasks.video_count, 0),
  COALESCE(points.charged, 0.000000)::text, COALESCE(points.refunded, 0.000000)::text,
  COALESCE(points.charged - points.refunded, 0.000000)::text
FROM calendar LEFT JOIN tasks USING (day) LEFT JOIN points USING (day)
ORDER BY calendar.day`

func (r readRepository) overview(ctx context.Context, owner string, days int, firstDate time.Time, timezone string, now time.Time) (Overview, error) {
	rows, err := r.q.Query(ctx, userOverviewSQL, owner, days, firstDate, timezone, now)
	if err != nil {
		return Overview{}, err
	}
	defer rows.Close()
	out := Overview{Days: make([]OverviewDay, 0, days)}
	for rows.Next() {
		var d OverviewDay
		if err := rows.Scan(&d.Date, &d.Text, &d.Image, &d.Video, &d.ChargedPoints, &d.RefundedPoints, &d.NetPoints); err != nil {
			return Overview{}, err
		}
		out.Days = append(out.Days, d)
	}
	return out, rows.Err()
}
