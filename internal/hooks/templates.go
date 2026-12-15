package hooks

import (
	"embed"
	"io/fs"
	"sort"
	"strings"
)

//go:embed all:templates
var embeddedTemplates embed.FS

// TemplateFile represents one canonical global hook script bundled in the binary.
type TemplateFile struct {
	RelPath string
	Content []byte
}

// CanonicalTemplates returns all embedded hook scripts sorted by relative path.
func CanonicalTemplates() ([]TemplateFile, error) {
	var out []TemplateFile
	err := fs.WalkDir(embeddedTemplates, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(path, "templates/")
		if rel == "" || strings.HasPrefix(rel, ".") {
			return nil
		}
		data, err := embeddedTemplates.ReadFile(path)
		if err != nil {
			return err
		}
		out = append(out, TemplateFile{RelPath: rel, Content: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out, nil
}
