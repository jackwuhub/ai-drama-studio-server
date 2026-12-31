package opsstats

import (
	"encoding/json"
	"strings"
	"time"
)

// NotificationDay is the same daily projection used by the operations overview.
type NotificationDay struct {
	Recharge       *RechargeSummary `json:"recharge"`
	Date           string           `json:"date"`
	NewUsers       *int64           `json:"new_users"`
	ActiveUsers    int64            `json:"active_users"`
	Calls          int64            `json:"calls"`
	Failed         int64            `json:"failed"`
	Cost           *string          `json:"cost"`
	Profit         *string          `json:"profit"`
	Coverage       *float64         `json:"coverage"`
	TopFailedModel string           `json:"top_failed_model"`
	TopFailedCount int64            `json:"top_failed_count"`
}

type RechargeSummary struct {
	Count     int64 `json:"count"`
	AmountFen int64 `json:"amount_fen"`
}

type NotificationSnapshot struct {
	GeneratedAt time.Time         `json:"generated_at"`
	Days        []NotificationDay `json:"days"`
}

// WithNotificationObserver enables a small result from the existing refresh
// statement. Configure it before starting refreshes. The callback runs after commit.
func (s *Service) WithNotificationObserver(fn func(NotificationSnapshot)) *Service {
	s.notificationObserver = fn
	return s
}

// Return only seven daily summaries from rows already produced by the refresh.
// No additional database round trip or scan of business tables is required.
func notificationRefreshSQL() string {
	q := strings.Replace(refreshSQL, "FROM amounts GROUP BY bucket_start\n), active_users AS (", "FROM amounts GROUP BY bucket_start\n  RETURNING bucket_start,jobs,failed,matched_jobs,unknown_jobs,matched_net_points,matched_upstream_usd\n), active_users AS (", 1)
	q = strings.Replace(q, "GROUP BY 1\n), model_activity AS (", "GROUP BY 1\n  RETURNING day,active_users\n), model_activity AS (", 1)
	marker := "INSERT INTO public.ops_stats_model_half_hour"
	i := strings.LastIndex(q, marker)
	if i < 0 {
		panic("missing model projection")
	}
	q = q[:i] + ", model_rows AS (" + q[i:] + `
  RETURNING bucket_start,offering_id,calls,failed
), daily AS (
 SELECT (bucket_start AT TIME ZONE 'Asia/Shanghai')::date AS day,
   sum(failed)::bigint AS failed, sum(matched_jobs) AS matched, sum(unknown_jobs) AS unknown,
   sum(matched_upstream_usd) AS cost, sum(matched_net_points)-sum(matched_upstream_usd) AS profit
 FROM inserted
 WHERE bucket_start >= (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date-6)::timestamp AT TIME ZONE 'Asia/Shanghai'
 GROUP BY 1
), model_daily AS (
 SELECT (bucket_start AT TIME ZONE 'Asia/Shanghai')::date AS day,offering_id,
 sum(calls)::bigint AS calls,sum(failed)::bigint AS failed
 FROM model_rows
 WHERE bucket_start >= (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date-6)::timestamp AT TIME ZONE 'Asia/Shanghai'
 GROUP BY 1,2
), dates AS (
 SELECT (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date-n) AS day FROM generate_series(0,6) n
)
SELECT COALESCE(jsonb_agg(jsonb_build_object(
 'date',to_char(d.day,'YYYY-MM-DD'), 'active_users',COALESCE(u.active_users,0),
 'new_users',CASE WHEN d.day=($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date
   AND EXTRACT(hour FROM $1::timestamptz AT TIME ZONE 'Asia/Shanghai')=21
   AND EXTRACT(minute FROM $1::timestamptz AT TIME ZONE 'Asia/Shanghai')<30
 THEN (SELECT count(*) FROM public.users WHERE created_at >=
   (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date)::timestamp AT TIME ZONE 'Asia/Shanghai'
   AND created_at < $1::timestamptz) END,
 'recharge',CASE WHEN d.day=($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date
   AND EXTRACT(hour FROM $1::timestamptz AT TIME ZONE 'Asia/Shanghai')=21
   AND EXTRACT(minute FROM $1::timestamptz AT TIME ZONE 'Asia/Shanghai')<30
 THEN (SELECT jsonb_build_object('count',count(*),'amount_fen',COALESCE(sum(price_fen),0))
   FROM public.payment_orders WHERE paid_at >=
   (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date)::timestamp AT TIME ZONE 'Asia/Shanghai'
   AND paid_at < $1::timestamptz) END,
 'calls',COALESCE((SELECT sum(m.calls) FROM model_daily m WHERE m.day=d.day),0),
 'failed',COALESCE(a.failed,0), 'cost',round(a.cost,12)::text, 'profit',round(a.profit,12)::text,
 'coverage',a.matched::double precision/NULLIF(a.matched+a.unknown,0)::double precision,
 'top_failed_model',COALESCE(top_model.display_name,''),
 'top_failed_count',COALESCE(top_model.failed,0)
 ) ORDER BY d.day),'[]'::jsonb)
FROM dates d LEFT JOIN daily a ON a.day=d.day LEFT JOIN active_users u ON u.day=d.day
LEFT JOIN LATERAL (
 SELECT o.display_name,m.failed FROM model_daily m JOIN public.model_offerings o ON o.id=m.offering_id
 WHERE m.day=d.day AND m.failed>0 ORDER BY m.failed DESC,m.offering_id LIMIT 1
) top_model ON true`
	return q
}

func decodeNotificationDays(raw []byte) ([]NotificationDay, error) {
	var days []NotificationDay
	err := json.Unmarshal(raw, &days)
	return days, err
}
