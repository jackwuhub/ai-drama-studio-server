package generation

import "errors"

// VideoRejection describes a local validation branch. Its values must be
// constant identifiers, never request data. Unwrap preserves error handling.
type VideoRejection struct {
	Stage  string
	Field  string
	Reason string
	err    error
}

func (e *VideoRejection) Error() string { return e.err.Error() }
func (e *VideoRejection) Unwrap() error { return e.err }

func videoRejection(err error, stage, field, reason string) error {
	if err == nil {
		return nil
	}
	var existing *VideoRejection
	if errors.As(err, &existing) {
		return err
	}
	return &VideoRejection{Stage: stage, Field: field, Reason: reason, err: err}
}

func videoStage(err error, protocol RawMediaProtocol, stage, reason string) error {
	if protocol != RawVideo {
		return err
	}
	return videoRejection(err, stage, "", reason)
}
