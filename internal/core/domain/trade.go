package domain

import (
	"errors"
	"time"

	"github.com/shopspring/decimal"
)

type Side string

const (
	SideBuy  Side = "buy"
	SideSell Side = "sell"
)

// Trade sizes are in shares, prices in USD per share.
type Trade struct {
	MarketID MarketID
	TokenID  TokenID
	Outcome  string
	Side     Side
	Price    decimal.Decimal
	Size     decimal.Decimal
	Wallet   WalletAddress
	At       time.Time
	TxHash   string

	Title     string // the market's question
	Slug      string
	EventSlug string
	Name      string // the wallet's name on Polymarket, if it has one
}

type Position struct {
	Wallet        WalletAddress
	MarketID      MarketID
	TokenID       TokenID
	Title         string // the market's question
	Outcome       string
	Size          decimal.Decimal
	AvgPrice      decimal.Decimal
	CurrentPrice  decimal.Decimal
	Value         decimal.Decimal
	RealizedPnL   decimal.Decimal
	UnrealizedPnL decimal.Decimal
	Redeemable    bool
}

type PricePoint struct {
	At    time.Time
	Price decimal.Decimal
	// Bucket is the span the point stands for, from At on, where Polymarket says: a
	// minute, 5 minutes, 30 minutes or 3 hours, by its age. Zero when it does not say.
	Bucket time.Duration
	// Settlement marks the point a resolved market's history ends with: its result, put
	// at the end of whatever window was asked for, even one long before it resolved.
	Settlement bool
}

// ErrTradeArchiveOff is the trade archive asked for while an admin has it off.
var ErrTradeArchiveOff = errors.New("the trade archive is off on this server: an admin can turn it on under Config, Trade archive")
