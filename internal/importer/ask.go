package importer

// Asker puts one choice to the person running import.
type Asker interface {
	Choose(question string, options []string, def int) int
}

// Defaults answers every question with its default (no terminal, --non-interactive).
type Defaults struct{}

func (Defaults) Choose(_ string, _ []string, def int) int { return def }
