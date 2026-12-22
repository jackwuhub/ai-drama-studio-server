package generation

import "context"

type textRelay struct {
	ctx            context.Context
	emit           func([]byte) error
	bytesWritten   func() int
	onForwarded    func()
	responseSeen   bool
	deliveryFailed bool
}

// forward runs after upstream validation and protocol projection. A successful
// callback alone is not enough when the downstream handler can buffer or skip
// frames. Keep reading upstream for billing even if downstream delivery fails.
func (r *textRelay) forward(frame []byte) error {
	r.responseSeen = true
	if r.deliveryFailed || r.ctx.Err() != nil {
		return nil
	}
	var before int
	if r.onForwarded != nil && r.bytesWritten != nil {
		before = r.bytesWritten()
	}
	if r.emit(frame) != nil {
		r.deliveryFailed = true
		return nil
	}
	if r.onForwarded != nil && (r.bytesWritten == nil || r.bytesWritten() > max(0, before)) {
		r.onForwarded()
		r.onForwarded = nil
	}
	return nil
}
