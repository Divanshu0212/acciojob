package llm

// DefaultUSDToINR is the planning exchange rate (PLANNING §4 cost model).
const DefaultUSDToINR = 92.4

// Model ids.
const (
	ModelHaiku  = "claude-haiku-5-5"  // default graded-deploy model
	ModelSonnet = "claude-sonnet-5-5" // escalation + LLM judge
)

// Price is USD per million tokens.
type Price struct {
	InputPerMTok       float64
	OutputPerMTok      float64
	CachedInputPerMTok float64 // cache reads
	CacheWritePerMTok  float64 // cache creation (5-minute TTL)
}

// Pricing turns Usage into rupees. Models missing from the map cost 0
// (free tiers). Adjust the map when list prices change.
type Pricing struct {
	USDToINR float64
	Models   map[string]Price
}

// DefaultAnthropicPricing returns list prices for the models we use:
// Haiku 5.5 $0.10 / $0.50 per MTok, cache reads at 10% of input, cache
// writes at 1.25x input; Sonnet 5.5 $2 / $10, cache reads $0.10 (the
// published Sonnet 5.5 cache-read price), cache writes 1.25x input.
func DefaultAnthropicPricing() Pricing {
	return Pricing{
		USDToINR: DefaultUSDToINR,
		Models: map[string]Price{
			ModelHaiku:  {InputPerMTok: 0.10, OutputPerMTok: 0.50, CachedInputPerMTok: 0.01, CacheWritePerMTok: 0.125},
			ModelSonnet: {InputPerMTok: 2.00, OutputPerMTok: 10.00, CachedInputPerMTok: 0.10, CacheWritePerMTok: 2.50},
		},
	}
}

// FreeTierPricing prices every model at 0 (Gemini / Groq free tiers).
func FreeTierPricing() Pricing { return Pricing{USDToINR: DefaultUSDToINR} }

// CostINR prices u for model.
func (p Pricing) CostINR(model string, u Usage) float64 {
	pr, ok := p.Models[model]
	if !ok {
		return 0
	}
	rate := p.USDToINR
	if rate <= 0 {
		rate = DefaultUSDToINR
	}
	usd := (float64(u.InputTokens)*pr.InputPerMTok +
		float64(u.CachedTokens)*pr.CachedInputPerMTok +
		float64(u.CacheWriteTokens)*pr.CacheWritePerMTok +
		float64(u.OutputTokens)*pr.OutputPerMTok) / 1e6
	return usd * rate
}
