package domain

import "time"

// Quote is an outcome token's best bid and ask at a moment, as recorded from the live
// market. A side with no orders has a zero Price; a Size is zero where the feed did not say
// how many shares the best level held.
type Quote struct {
	TokenID TokenID
	At      time.Time
	Bid     Level
	Ask     Level
}
