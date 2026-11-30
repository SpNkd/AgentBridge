package ctxengine

import (
	"fmt"
	"strings"
)

func projectOutputGuidance(projectRoot string) string {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		root = "the active project workspace"
	}
	root = strings.NewReplacer("\n", " ", "\r", " ", "`", "'").Replace(root)
	return fmt.Sprintf("Save persistent project files and deliverables (source, documents, presentations, reports, generated files) inside the active project rooted at `%s`, or an appropriate subdirectory. Never leave a deliverable only in a harness-private directory such as `~/.gemini/antigravity/brain/`. If a tool stages output privately, copy it into the active project before finishing and report its project-relative path. Keep harness session state in its normal private storage.", root)
}
