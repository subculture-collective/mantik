package theory

import "slices"

// Cutoff is the last day of a model's training data, as its provider
// publishes it. LastDay is inclusive. A provider that publishes only a month
// gives that month's last day. Published keeps the provider's own words.
type Cutoff struct {
	Model     string `json:"model"`
	LastDay   string `json:"last_day"`
	Published string `json:"published"`
	Source    string `json:"source"`
}

// anthropicModels is Anthropic's model overview, whose "Latest models" table
// lists each model's training data cutoff. Read on 2026-12-12.
const anthropicModels = "https://platform.claude.com/docs/en/about-claude/models/overview"

// cutoffs is the reviewed table of training cutoffs. Add a model only with a
// date its provider publishes, and cite the page. A model that is not listed,
// and an empty model name (the provider's default), has no known cutoff.
var cutoffs = []Cutoff{
	{Model: "claude-fable-5-2", LastDay: "2026-06-30", Published: "Jun 2026", Source: anthropicModels},
	{Model: "claude-haiku-5-5", LastDay: "2026-06-30", Published: "Jun 2026", Source: anthropicModels},
	{Model: "claude-opus-5-5", LastDay: "2026-06-30", Published: "Jun 2026", Source: anthropicModels},
	{Model: "claude-sonnet-5-5", LastDay: "2026-06-30", Published: "Jun 2026", Source: anthropicModels},
}

// TrainingCutoff returns the published training cutoff of the model.
func TrainingCutoff(model string) (Cutoff, bool) {
	i := slices.IndexFunc(cutoffs, func(c Cutoff) bool { return c.Model == model })
	if model == "" || i < 0 {
		return Cutoff{}, false
	}
	return cutoffs[i], true
}

// TrainingCutoffs lists the reviewed table.
func TrainingCutoffs() []Cutoff { return slices.Clone(cutoffs) }
