package schema

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// MySQLTableNames returns the names owned by the native migration history,
// including tables removed or renamed by a later migration.
func MySQLTableNames() (map[string]bool, error) {
	names := map[string]bool{"schema_migrations": true}
	files, err := fs.Glob(sqlFiles, "database/mysql/*.up.sql")
	if err != nil {
		return nil, err
	}
	pattern := regexp.MustCompile("(?i)\\b(?:(?:CREATE|DROP|ALTER|RENAME|TRUNCATE)\\s+TABLE\\s+(?:IF\\s+(?:NOT\\s+)?EXISTS\\s+)?|RENAME\\s+TO\\s+)`?([a-z_][a-z_0-9]*)`?")
	for _, f := range files {
		data, err := sqlFiles.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read migration: %w", err)
		}
		for _, match := range pattern.FindAllStringSubmatch(string(data), -1) {
			names[strings.ToLower(match[1])] = true
		}
	}
	return names, nil
}
