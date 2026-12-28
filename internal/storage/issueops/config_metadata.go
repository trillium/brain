package issueops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// SetConfigInTx sets a configuration value within an existing transaction.
// Normalizes issue_prefix by stripping trailing hyphens.
//
// On the unified database with a wrapper-pinned namespace the value is
// written to the re-keyed brain_unified_config under that namespace, so the
// store addresses its own settings instead of the template store's shared
// key space (engdocs/design/brain-single-database.md, "What changes shape").
func SetConfigInTx(ctx context.Context, tx DBTX, key, value string) error {
	if key == "issue_prefix" {
		value = strings.TrimSuffix(value, "-")
	}
	sc := UnifiedScopeForTx(ctx, tx)
	var query string
	var args []any
	if sc.Enabled() {
		query = "REPLACE INTO " + sc.name(utConfig) + " (`store`, `key`, value) VALUES (?, ?, ?)"
		args = []any{sc.Store, key, value}
	} else {
		query = "REPLACE INTO config (`key`, value) VALUES (?, ?)"
		args = []any{key, value}
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("set config %s: %w", key, err)
	}
	return nil
}

// getConfigValueInTx is the scoped read of one config row. Returns
// ("", sql.ErrNoRows) when the key does not exist, mirroring
// GetConfigInTx's documented contract so existing error checks keep working.
func getConfigValueInTx(ctx context.Context, tx DBTX, key string) (string, error) {
	sc := UnifiedScopeForTx(ctx, tx)
	return getConfigValueInScope(ctx, tx, sc, key)
}

func getConfigValueInScope(ctx context.Context, tx DBTX, sc UnifiedScope, key string) (string, error) {
	var value string
	err := tx.QueryRowContext(ctx, sc.configReadQuery(), append(sc.configReadArgs(), key)...).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.ErrNoRows
	}
	if err != nil {
		return "", fmt.Errorf("get config %s: %w", key, err)
	}
	return value, nil
}

// GetConfigInTx retrieves a configuration value within an existing transaction.
// Returns ("", nil) if the key does not exist.
func GetConfigInTx(ctx context.Context, tx DBTX, key string) (string, error) {
	value, err := getConfigValueInTx(ctx, tx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func GetConfigInScope(ctx context.Context, tx DBTX, sc UnifiedScope, key string) (string, error) {
	value, err := getConfigValueInScope(ctx, tx, sc, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// GetAllConfigInTx retrieves all configuration key-value pairs within an
// existing transaction — the namespace's pairs when scoped.
func GetAllConfigInTx(ctx context.Context, tx DBTX) (map[string]string, error) {
	sc := UnifiedScopeForTx(ctx, tx)
	query := "SELECT `key`, value FROM config"
	args := []any{}
	if sc.Enabled() {
		query = "SELECT `key`, value FROM " + sc.name(utConfig) + " WHERE `store` = ?"
		args = []any{sc.Store}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("get all config: %w", err)
	}
	defer rows.Close()

	result := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("get all config: scan: %w", err)
		}
		result[k] = v
	}
	return result, rows.Err()
}

// ConfigPrefixLikeQuery is the one SELECT for prefix-scoped config reads.
// Its explicit ESCAPE character pairs with ConfigPrefixPattern's escaping
// ('!' rather than backslash: the engine does not treat backslash as the
// default LIKE escape, and '!' avoids literal-vs-placeholder ambiguity);
// keeping query and pattern builder side by side is what stops them drifting.
const ConfigPrefixLikeQuery = "SELECT `key`, value FROM config WHERE `key` LIKE ? ESCAPE '!'"

// ConfigPrefixPattern builds the LIKE pattern that matches config keys
// starting with the given literal prefix, escaping LIKE metacharacters
// (%, _) and the escape character itself so the prefix always matches
// literally. Use only with ConfigPrefixLikeQuery.
func ConfigPrefixPattern(prefix string) string {
	return strings.NewReplacer(`!`, `!!`, `%`, `!%`, `_`, `!_`).Replace(prefix) + "%"
}

// GetConfigByPrefixInTx retrieves the configuration pairs whose key starts
// with prefix, within an existing transaction. The filter runs in SQL so a
// scoped read of a large config/kv store (e.g. one mailbox out of thousands
// of kv mail envelopes) does not serialize the whole table.
func GetConfigByPrefixInTx(ctx context.Context, tx DBTX, prefix string) (map[string]string, error) {
	rows, err := tx.QueryContext(ctx, ConfigPrefixLikeQuery, ConfigPrefixPattern(prefix))
	if err != nil {
		return nil, fmt.Errorf("get config by prefix %s: %w", prefix, err)
	}
	defer rows.Close()

	result := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("get config by prefix %s: scan: %w", prefix, err)
		}
		result[k] = v
	}
	return result, rows.Err()
}

// SetMetadataInTx sets a metadata value within an existing transaction.
func SetMetadataInTx(ctx context.Context, tx DBTX, key, value string) error {
	sc := UnifiedScopeForTx(ctx, tx)
	var query string
	var args []any
	if sc.Enabled() {
		query = "REPLACE INTO " + sc.name(utMetadata) + " (`store`, `key`, value) VALUES (?, ?, ?)"
		args = []any{sc.Store, key, value}
	} else {
		query = "REPLACE INTO metadata (`key`, value) VALUES (?, ?)"
		args = []any{key, value}
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("set metadata %s: %w", key, err)
	}
	return nil
}

// getMetadataValueInTx is the scoped read of one metadata row. Returns
// sql.ErrNoRows when absent so callers that check for it keep working.
func getMetadataValueInTx(ctx context.Context, tx DBTX, key string) (string, error) {
	sc := UnifiedScopeForTx(ctx, tx)
	query := "SELECT value FROM " + sc.name(utMetadata) + " WHERE `key` = ?"
	args := []any{key}
	if sc.Enabled() {
		query = "SELECT value FROM " + sc.name(utMetadata) + " WHERE `store` = ? AND `key` = ?"
		args = []any{sc.Store, key}
	}
	var value string
	err := tx.QueryRowContext(ctx, query, args...).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.ErrNoRows
	}
	if err != nil {
		return "", fmt.Errorf("get metadata %s: %w", key, err)
	}
	return value, nil
}

// GetMetadataInTx retrieves a metadata value within an existing transaction.
// Returns ("", nil) if the key does not exist.
func GetMetadataInTx(ctx context.Context, tx DBTX, key string) (string, error) {
	value, err := getMetadataValueInTx(ctx, tx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// SetLocalMetadataInTx sets a value in the dolt-ignored local_metadata table
// within an existing transaction. Used for clone-local state that should not
// generate merge conflicts (tip timestamps, version stamps, sync cursors).
func SetLocalMetadataInTx(ctx context.Context, tx DBTX, key, value string) error {
	sc := UnifiedScopeForTx(ctx, tx)
	var query string
	var args []any
	if sc.Enabled() {
		query = "REPLACE INTO " + sc.name(utLocalMetadata) + " (`store`, `key`, value) VALUES (?, ?, ?)"
		args = []any{sc.Store, key, value}
	} else {
		query = "REPLACE INTO local_metadata (`key`, value) VALUES (?, ?)"
		args = []any{key, value}
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("set local metadata %s: %w", key, err)
	}
	return nil
}

// getLocalMetadataValueInTx is the scoped read of one local_metadata row.
func getLocalMetadataValueInTx(ctx context.Context, tx DBTX, key string) (string, error) {
	sc := UnifiedScopeForTx(ctx, tx)
	query := "SELECT value FROM " + sc.name(utLocalMetadata) + " WHERE `key` = ?"
	args := []any{key}
	if sc.Enabled() {
		query = "SELECT value FROM " + sc.name(utLocalMetadata) + " WHERE `store` = ? AND `key` = ?"
		args = []any{sc.Store, key}
	}
	var value string
	err := tx.QueryRowContext(ctx, query, args...).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.ErrNoRows
	}
	if err != nil {
		return "", fmt.Errorf("get local metadata %s: %w", key, err)
	}
	return value, nil
}

// GetLocalMetadataInTx retrieves a value from the dolt-ignored local_metadata
// table within an existing transaction. Returns ("", nil) if the key does not exist.
func GetLocalMetadataInTx(ctx context.Context, tx DBTX, key string) (string, error) {
	value, err := getLocalMetadataValueInTx(ctx, tx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}
