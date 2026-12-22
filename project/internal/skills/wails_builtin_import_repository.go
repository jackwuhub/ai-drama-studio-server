package skills

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type WailsBuiltinReplacement struct {
	Added, Updated, Retired, Overrides, Shadowed int64
}

// Match only source-managed rows, not server-owned stage slots or uploads.
const wailsSourcePathsSQL = `split_part(path, '/', 1) IN ('core', 'library', 'vprompt', 'h3', 'modelscope') AND path LIKE '%/%' AND path <> 'library/combat'`

// ReplaceWailsBuiltins swaps the Wails source set without rewriting operator
// overrides, document metadata, uploaded options, or historical skill runs.
func ReplaceWailsBuiltins(ctx context.Context, pool *pgxpool.Pool, manuals map[string]string, backup func([]Manual) error) (WailsBuiltinReplacement, error) {
	keys, bodies, err := wailsReplacementArrays(manuals)
	if err != nil || backup == nil {
		return WailsBuiltinReplacement{}, ErrInvalidManual
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return WailsBuiltinReplacement{}, errors.New("无法开始内置手册替换事务")
	}
	defer tx.Rollback(context.Background())
	result, err := replaceWailsBuiltinsTx(ctx, tx, keys, bodies, backup)
	if err != nil {
		return WailsBuiltinReplacement{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WailsBuiltinReplacement{}, errors.New("无法确认内置手册替换事务已提交，请先核对数据库状态")
	}
	return result, nil
}

func wailsReplacementArrays(manuals map[string]string) ([]string, []string, error) {
	keys := make([]string, 0, len(manuals))
	sections := make(map[string]bool)
	for key, body := range manuals {
		section, _, ok := strings.Cut(key, "/")
		if !ok || (section != "core" && section != "library" && section != "vprompt") || key == "library/combat" || CanonicalManualKey(key) != key || validateManual(key, body) != nil {
			return nil, nil, ErrInvalidManual
		}
		keys = append(keys, key)
		sections[section] = true
	}
	if len(sections) != 3 || manuals[projectContract] == "" {
		return nil, nil, ErrInvalidManual
	}
	sort.Strings(keys)
	bodies := make([]string, len(keys))
	for i, key := range keys {
		bodies[i] = manuals[key]
	}
	return keys, bodies, nil
}

func replaceWailsBuiltinsTx(ctx context.Context, tx pgx.Tx, keys, bodies []string, backup func([]Manual) error) (result WailsBuiltinReplacement, err error) {
	// Block competing writes while preparing the backup and swapping the set;
	// readers continue to see the last committed version.
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return result, errors.New("无法设置手册事务锁超时")
	}
	if _, err = tx.Exec(ctx, `LOCK TABLE skill_manuals IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return result, errors.New("无法锁定内置手册库，请确认没有并发维护")
	}
	rows, err := tx.Query(ctx, `SELECT path, body, source, revision FROM skill_manuals WHERE source = 'builtin' AND `+wailsSourcePathsSQL+` ORDER BY path`)
	if err != nil {
		return result, errors.New("无法读取旧内置手册")
	}
	previous, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (m Manual, err error) {
		err = row.Scan(&m.Path, &m.Body, &m.Source, &m.Revision)
		return
	})
	if err != nil {
		return result, errors.New("无法读取完整的旧内置手册")
	}
	if err := backup(previous); err != nil {
		return result, err
	}
	old := make(map[string]string, len(previous))
	for _, m := range previous {
		old[m.Path] = m.Body
	}
	for i, key := range keys {
		if body, ok := old[key]; !ok {
			result.Added++
		} else if body != bodies[i] {
			result.Updated++
		}
	}
	const incoming = `FROM unnest($1::text[], $2::text[]) AS incoming(path, body)`
	changed, err := tx.Exec(ctx, `INSERT INTO skill_manuals (path, source, body)
		SELECT path, 'builtin', body `+incoming+`
		ON CONFLICT (path, source) DO UPDATE SET body = EXCLUDED.body,
		revision = skill_manuals.revision + 1, updated_at = now()
		WHERE skill_manuals.body IS DISTINCT FROM EXCLUDED.body`, keys, bodies)
	if err != nil || changed.RowsAffected() != result.Added+result.Updated {
		return result, errors.New("新版内置手册写入或计数核对失败")
	}
	retired, err := tx.Exec(ctx, `DELETE FROM skill_manuals WHERE source = 'builtin' AND `+wailsSourcePathsSQL+` AND NOT (path = ANY($1::text[]))`, keys)
	if err != nil {
		return result, errors.New("退役旧内置手册失败")
	}
	result.Retired = retired.RowsAffected()
	var present, matched int64
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM skill_manuals WHERE source = 'builtin' AND `+wailsSourcePathsSQL+`),
		(SELECT count(*) `+incoming+` JOIN skill_manuals m ON m.path = incoming.path AND m.source = 'builtin' AND m.body = incoming.body),
		(SELECT count(*) FROM skill_manuals WHERE source = 'override'),
		(SELECT count(*) FROM skill_manuals WHERE source = 'override' AND path = ANY($1::text[]))`, keys, bodies).
		Scan(&present, &matched, &result.Overrides, &result.Shadowed)
	if err != nil || present != int64(len(keys)) || matched != present {
		return result, fmt.Errorf("内置手册回读校验失败：期望 %d 份", len(keys))
	}
	return result, nil
}
