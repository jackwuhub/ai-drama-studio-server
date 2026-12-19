package auth

import (
	"context"
	"time"
)

func (r readRepository) operatorOperations(ctx context.Context, at *time.Time, id string, limit int, account string) ([]Operation, error) {
	query := `SELECT e.id::text,e.actor_type,COALESCE(e.actor_id::text,''),
		COALESCE(a.account,''),e.action,e.resource_type,COALESCE(e.resource_id::text,''),e.outcome,e.occurred_at
		FROM audit_events e LEFT JOIN operators a ON a.id=e.actor_id WHERE e.actor_type='operator'`
	const tail = `($1::timestamptz IS NULL OR (e.occurred_at,e.id) < ($1,NULLIF($2,'')::uuid)) ORDER BY e.occurred_at DESC,e.id DESC LIMIT $3`
	args := []any{at, id, limit}
	if account != "" {
		query += ` AND a.account_normalized=lower($4)`
		args = append(args, account)
	}
	rows, err := r.q.Query(ctx, query+` AND `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Operation, 0, limit)
	for rows.Next() {
		var event Operation
		if err := rows.Scan(&event.ID, &event.ActorType, &event.ActorID, &event.ActorAccount, &event.Action, &event.ResourceType, &event.ResourceID, &event.Outcome, &event.OccurredAt); err != nil {
			return nil, err
		}
		items = append(items, event)
	}
	return items, rows.Err()
}

func recordOperation(ctx context.Context, q writeQueryer, p Principal, action, resourceType, resourceID string) error {
	_, err := q.Exec(ctx, `INSERT INTO audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		VALUES(gen_random_uuid(),$1,$2,$3,$4,NULLIF($5,'')::uuid,'succeeded')`, p.Domain, p.ID, action, resourceType, resourceID)
	return err
}
