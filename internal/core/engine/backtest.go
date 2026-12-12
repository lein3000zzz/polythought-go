package engine

import "slices"

// InBacktests is the setting of a node that cannot look back: one that calls or reads
// something outside as it is now, not as it was, such as an HTTP request or a model. It
// says what a backtest does with the node.
const InBacktests = "inBacktests"

// What a backtest does with a node that cannot look back.
const (
	BacktestRefuse = "refuse" // the backtest does not start, naming the node
	BacktestLive   = "live"   // it runs as it would now, seeing today, flagged
	BacktestSkip   = "skip"   // it does not run: its items go on unchanged
)

// InBacktestsParam is the InBacktests setting, for a node type that cannot look back.
func InBacktestsParam() ParamSpec {
	return ParamSpec{
		Name: InBacktests, Label: "In backtests", Kind: ParamString, Default: BacktestRefuse,
		Options: []string{BacktestRefuse, BacktestLive, BacktestSkip},
		Description: "What a backtest does with this node, which cannot see the past as it was. refuse: the " +
			"backtest does not start, and says so. live: it runs as it would now, seeing today, and the report " +
			"flags it. skip: it does not run, and its items go on unchanged out of its first output.",
	}
}

// LooksBack says whether a backtest can run nodes of the type as they would have run then:
// false for those with the InBacktests setting.
func (t NodeType) LooksBack() bool {
	return !slices.ContainsFunc(t.Params, func(p ParamSpec) bool { return p.Name == InBacktests })
}
