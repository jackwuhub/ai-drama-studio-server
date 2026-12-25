package generation

import (
	"context"
	"github.com/jackc/pgx/v5"
)

func (r repository) xiaoxiaoStatementJobs(ctx context.Context, requestID string) (RecentStatementReport, []pendingDispatch, error) {
	var report RecentStatementReport
	if requestID == "" {
		if err := r.tx.QueryRow(ctx, `SELECT statement_timestamp()-interval '20 minutes',statement_timestamp()`).Scan(&report.Since, &report.Until); err != nil {
			return report, nil, err
		}
	}
	query := `SELECT j.user_id::text,j.id::text,j.capability FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao'
 AND j.capability IN ('text','image_generation','image_edit','video_generation')`
	var rows pgx.Rows
	var err error
	if requestID != "" {
		rows, err = r.tx.Query(ctx, query+` AND c.upstream_request_id=$1`, requestID)
	} else {
		rows, err = r.tx.Query(ctx, query+` AND j.created_at >= $1 AND j.created_at < $2 ORDER BY j.created_at,j.id`, report.Since, report.Until)
	}
	if err != nil {
		return report, nil, err
	}
	defer rows.Close()
	var jobs []pendingDispatch
	for rows.Next() {
		var d pendingDispatch
		var capability string
		if err = rows.Scan(&d.UserID, &d.JobID, &capability); err != nil {
			return report, nil, err
		}
		switch capability {
		case "text":
			report.Text++
		case "image_generation", "image_edit":
			report.Images++
		case "video_generation":
			report.Videos++
		}
		jobs = append(jobs, d)
	}
	if err = rows.Err(); err != nil {
		return report, nil, err
	}
	if requestID != "" && len(jobs) != 1 {
		return report, nil, ErrEvidence
	}
	return report, jobs, nil
}
