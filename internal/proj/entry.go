package proj

import "sftpx/internal/registry"

// TargetOf is Resolve for a registry entry the caller already has (the dashboard's Start and Stop).
func TargetOf(entry registry.Project) (Target, error) {
	return target(entry.Path, entry)
}
