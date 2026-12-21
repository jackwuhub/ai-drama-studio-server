package auth

import "context"

func recordOperatorAudit(ctx context.Context, q writeQueryer, actorID, action, resourceType, resourceID string) error {
	_, err := q.Exec(ctx, `INSERT INTO audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		VALUES(gen_random_uuid(),'operator',$1,$2,$3,$4,'succeeded')`, actorID, action, resourceType, resourceID)
	return err
}
