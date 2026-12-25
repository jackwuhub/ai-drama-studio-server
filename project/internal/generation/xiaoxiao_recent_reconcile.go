package generation

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/xiaoxiao"
)

// RecentStatementReport contains counts only. Window bounds are supplied by
// the database so the operation has a stable, auditable scope.
type RecentStatementReport struct {
	Since, Until                                                               time.Time
	Total, AlreadyConfirmed, Confirmed, NoRequest, Legacy, Unavailable, Failed int
	Refreshed                                                                  int
	Text, Images, Videos                                                       int
}

// ReconcileRecentXiaoxiaoStatements imports existing statements without
// submitting generation requests. Apply must be explicitly enabled.
func (s *Service) ReconcileRecentXiaoxiaoStatements(ctx context.Context, apply bool) (RecentStatementReport, error) {
	return s.reconcileXiaoxiaoStatementScope(ctx, "", apply)
}

// ReconcileXiaoxiaoStatementForRequest checks a specifically identified
// existing request. Multiple local matches are rejected before any writes.
func (s *Service) ReconcileXiaoxiaoStatementForRequest(ctx context.Context, requestID string, apply bool) (RecentStatementReport, error) {
	if requestID == "" || len(requestID) > 240 {
		return RecentStatementReport{}, ErrEvidence
	}
	return s.reconcileXiaoxiaoStatementScope(ctx, requestID, apply)
}

func (s *Service) reconcileXiaoxiaoStatementScope(ctx context.Context, requestID string, apply bool) (RecentStatementReport, error) {
	var report RecentStatementReport
	if s == nil || s.DB == nil {
		return report, ErrServiceUnavailable
	}
	var jobs []pendingDispatch
	err := s.updateDispatch(ctx, func(r repository) error {
		var err error
		report, jobs, err = r.xiaoxiaoStatementJobs(ctx, requestID)
		return err
	})
	if err != nil {
		return report, err
	}
	return s.reconcileXiaoxiaoStatementJobs(ctx, jobs, report, apply)
}

func (s *Service) reconcileXiaoxiaoStatementJobs(ctx context.Context, jobs []pendingDispatch, report RecentStatementReport, apply bool) (RecentStatementReport, error) {
	report.Total = len(jobs)
	for _, job := range jobs {
		d, err := s.lookup(ctx, job.UserID, "", job.JobID, false)
		if err != nil {
			report.Failed++
			continue
		}
		already := d.StatementConfirmed && d.BillPosted
		if already {
			report.AlreadyConfirmed++
			if !apply {
				continue
			}
		}
		if d.XiaoxiaoTerms == nil {
			report.Legacy++
			continue
		}
		if d.RequestID == "" {
			report.NoRequest++
			continue
		}
		clients, ok := s.upstreamClients(models.XiaoxiaoCatalogScope)
		if !ok || clients.XiaoxiaoStatement == nil {
			report.Unavailable++
			continue
		}
		if !apply {
			continue
		}
		query, cancel := context.WithTimeout(ctx, 12*time.Second)
		err = s.xiaoxiaoStatus.verify(query, clients.XiaoxiaoStatement, d.XiaoxiaoTerms.QuotaPerCNY)
		var evidence xiaoxiao.BillingEvidence
		if err == nil {
			evidence, err = clients.XiaoxiaoStatement.BillingConsumption(query, d.RequestID, d.Model)
		}
		cancel()
		if err != nil {
			report.Unavailable++
			continue
		}
		if !verifiesXiaoxiaoStatement(d, evidence) {
			report.Failed++
			continue
		}
		if already {
			var changed bool
			err = s.updateDispatch(ctx, func(r repository) error {
				var refreshErr error
				changed, refreshErr = r.refreshXiaoxiaoStatementDimensions(ctx, job.UserID, d, evidence)
				return refreshErr
			})
			if err != nil {
				report.Failed++
			} else if changed {
				report.Refreshed++
			}
			continue
		}
		err = s.updateDispatch(ctx, func(r repository) error {
			return r.applyXiaoxiaoStatement(ctx, job.UserID, d, *d.XiaoxiaoTerms, &evidence)
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return report, err
			}
			report.Failed++
			continue
		}
		after, err := s.lookup(ctx, job.UserID, "", job.JobID, false)
		if err != nil {
			report.Failed++
			continue
		}
		if after.StatementConfirmed && after.BillPosted {
			report.Confirmed++
		} else {
			report.Failed++
		}
	}
	return report, nil
}
