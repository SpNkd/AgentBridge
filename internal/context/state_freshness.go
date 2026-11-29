package ctxengine

import (
	"strconv"
	"strings"
)

// recordedGitRevision extracts the generated Git marker from either the legacy
// sync summary or the iteration-finish summary format.
func recordedGitRevision(state string) (branch, head string, ok bool) {
	for _, line := range strings.Split(state, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- Git Branch:") && !strings.HasPrefix(line, "- Git:") {
			continue
		}
		parts := strings.Split(line, "`")
		if len(parts) >= 4 && parts[1] != "" && parts[3] != "" {
			return parts[1], parts[3], true
		}
	}
	return "", "", false
}

// recordedDirtyCount reads the generated dirty-file count from either state
// summary format. It returns false when the document has no Git count marker.
func recordedDirtyCount(state string) (int, bool) {
	for _, line := range strings.Split(state, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- Dirty Files:") {
			count, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "- Dirty Files:")))
			return count, err == nil
		}
		if strings.HasPrefix(line, "- Git:") && strings.Contains(line, " dirty paths") {
			fields := strings.Fields(line)
			for i, field := range fields {
				if field == "dirty" && i > 0 {
					count, err := strconv.Atoi(fields[i-1])
					return count, err == nil
				}
			}
		}
	}
	return 0, false
}
