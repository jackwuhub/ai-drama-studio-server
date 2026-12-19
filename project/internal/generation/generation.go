// Package generation defines the fail-closed decisions at the boundary between
// admission, a durable upstream submission and wallet settlement. It is pure:
// its callers must implement DB transactions and upstream transport separately.
package generation

import (
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/wallet"
)

var (
	ErrAdmission  = errors.New("generation admission not independently verified")
	ErrTransition = errors.New("unsafe generation transition")
	ErrEvidence   = errors.New("generation outcome requires verified upstream evidence")
)

// Admission is an immutable snapshot to be assembled by a trusted adapter,
// inside the SAME transaction that marks the quote consumed, inserts the job
// and upstream-call intent, and invokes wallet.ReservationService.ReserveTx.
// A published status, catalog price or client-supplied flags are not evidence.
// In particular the current migration has no persisted publication review:
// production adapters MUST fail rather than manufacture these fields.
type Admission struct {
	UserID, KeyID, OfferingID, QuoteID string
	MembershipActive                   bool // server time and user identity checked under transaction
	Model                              models.Offering
	Price                              pricing.Version // independently approved executable price
	Quote                              pricing.Quote   // bound to this user, Key, request and parameters in storage
	KeyActive, KeyAllowsOffering       bool            // only when KeyID != ""; lock/recheck at reservation
	QuoteOwner, QuoteParametersMatch   bool            // authenticated owner and canonical request fingerprint
	QuoteConsumed                      bool
	Now                                time.Time // server clock, never a client timestamp
}

// ReservePlan is NOT an authorization token. It merely describes inputs to a
// caller-owned transaction; revalidate all mutable gates under locks before
// committing a job and its reservation together. Never call upstream on a plan.
type ReservePlan struct {
	UserID, KeyID, OfferingID, QuoteID, PriceVersionID string
	MaxPoints                                          wallet.Amount
}

func Plan(a Admission) (ReservePlan, error) {
	if a.UserID == "" || a.OfferingID == "" || a.QuoteID == "" || a.Now.IsZero() ||
		!a.MembershipActive || !a.QuoteOwner || !a.QuoteParametersMatch || a.QuoteConsumed ||
		(a.KeyID != "" && (!a.KeyActive || !a.KeyAllowsOffering)) ||
		a.Model.ID != a.OfferingID || a.Model.Status != "published" ||
		a.Model.PublishedAt.IsZero() || a.Now.Before(a.Model.PublishedAt) ||
		len(models.PublicationFailures(a.Model, a.Now)) != 0 ||
		a.Model.Pricing.VersionID != a.Price.ID || a.Model.Pricing.Unit != string(a.Price.Rule.Unit) ||
		a.Model.Pricing.MaxPoints == "" || a.Price.OfferingID != a.OfferingID ||
		pricing.ValidateQuoteUse(a.Quote, a.Price, a.OfferingID, a.Now, a.QuoteConsumed) != nil {
		return ReservePlan{}, ErrAdmission
	}
	// Public reviewed cap must not understate this request's frozen maximum.
	cap, err := wallet.ParseAmount(a.Model.Pricing.MaxPoints)
	if err != nil || cap.Cmp(a.Quote.MaxPoints) < 0 {
		return ReservePlan{}, ErrAdmission
	}
	// Recalculate from the executable approved rule; an already-issued quote
	// may use a since-retired version, but cannot trust stored totals alone.
	maximum, err := pricing.Calculate(a.Price.Rule, a.Quote.Maximum)
	if err != nil || maximum.Cmp(a.Quote.MaxPoints) != 0 {
		return ReservePlan{}, ErrAdmission
	}
	quoted, err := pricing.Calculate(a.Price.Rule, a.Quote.Expected)
	if err != nil || quoted.Cmp(a.Quote.QuotedPoints) != 0 {
		return ReservePlan{}, ErrAdmission
	}
	return ReservePlan{a.UserID, a.KeyID, a.OfferingID, a.QuoteID, a.Price.ID, maximum}, nil
}

// Phase values mirror migration 000001 generation_jobs.status. submit_unknown
// includes every outcome requiring reconciliation (including complete SSE with
// no trustworthy usage); it never grants permission to resubmit.
type Phase string

const (
	Reserved      Phase = "reserved"
	Queued        Phase = "queued"
	Submitting    Phase = "submitting"
	Running       Phase = "running"
	Succeeded     Phase = "succeeded"
	Failed        Phase = "failed"
	SubmitUnknown Phase = "submit_unknown"
)

type Event string

const (
	Claim          Event = "claim"           // persist submitting AND upstream_calls row before POST
	Accepted       Event = "accepted"        // positively identified upstream acceptance
	Uncertain      Event = "uncertain"       // timeout/transport error/partial SSE; never retry POST
	Complete       Event = "complete"        // complete upstream result, not just a partial SSE frame
	NoResult       Event = "no_result"       // authoritative failure AND no deliverable result
	ReconcileUsage Event = "reconcile_usage" // trustworthy usage plus completed result, no new POST
)

type Job struct {
	Phase         Phase
	JobID         string
	CallID        string
	ReservationID string
	UserID        string
	Quote         pricing.Quote
	Price         pricing.Version
}

// Evidence must be produced by a trusted server-side verifier, not passed
// through from a client or estimated from text length. The verifier binds
// request/call identifiers, checks complete response or authoritative log,
// validates disjoint billable dimensions and confirms result completeness.
type Evidence struct {
	CallID           string
	ResultComplete   bool
	UsageVerified    bool
	Usage            pricing.Usage
	NoResultVerified bool
}

// ObserveText never promotes a transport usage block into billable usage: the
// per-model verifier must separately validate its provenance and cache splits.
// A delivered prefix, [DONE] without normal EOF, or downstream write error is
// uncertain even if frames were already visible to the client.
func ObserveText(callID string, result textstream.Result, streamErr error) (Event, Evidence) {
	if streamErr != nil || !result.Complete {
		return Uncertain, Evidence{CallID: callID}
	}
	return Complete, Evidence{CallID: callID, ResultComplete: true}
}

type Action string

const (
	Hold    Action = "hold"
	Settle  Action = "settle"
	Release Action = "release"
)

type Decision struct {
	Phase  Phase
	Action Action
	Points wallet.Amount // meaningful only with Settle
}

// Advance is a pure projection. Persist its phase, a matching usage record and
// the wallet settlement/release in ONE transaction; roll back all on failure.
// A failed persistence or ambiguous commit must be reconciled by job ID before
// another transition. The upstream POST is never replayed by this function.
func Advance(j Job, event Event, e Evidence) (Decision, error) {
	if j.JobID == "" || j.CallID == "" || j.ReservationID == "" || j.UserID == "" {
		return Decision{}, ErrTransition
	}
	if event == Claim {
		if j.Phase == Queued || j.Phase == Reserved {
			return Decision{Phase: Submitting, Action: Hold}, nil
		}
		return Decision{}, ErrTransition
	}
	if j.Phase == Submitting && event == Accepted && e.CallID == j.CallID {
		return Decision{Phase: Running, Action: Hold}, nil
	}
	if (j.Phase == Submitting || j.Phase == Running) && event == Uncertain {
		return Decision{Phase: SubmitUnknown, Action: Hold}, nil
	}
	if j.Phase != Submitting && j.Phase != Running && j.Phase != SubmitUnknown {
		return Decision{}, ErrTransition
	}
	if e.CallID != j.CallID {
		return Decision{}, ErrEvidence
	}
	switch event {
	case NoResult:
		if !e.NoResultVerified || e.ResultComplete || e.UsageVerified {
			return Decision{}, ErrEvidence
		}
		return Decision{Phase: Failed, Action: Release}, nil
	case Complete, ReconcileUsage:
		if event == ReconcileUsage && j.Phase != SubmitUnknown {
			return Decision{}, ErrTransition
		}
		if !e.ResultComplete || !e.UsageVerified {
			return Decision{Phase: SubmitUnknown, Action: Hold}, nil
		}
		points, err := pricing.Settle(j.Quote, j.Price, e.Usage)
		if err != nil {
			return Decision{Phase: SubmitUnknown, Action: Hold}, nil
		}
		return Decision{Phase: Succeeded, Action: Settle, Points: points}, nil
	default:
		return Decision{}, ErrTransition
	}
}
