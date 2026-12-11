"""Polymarket's data, through Polythought's cache: markets, books, prices and trades."""

from __future__ import annotations

import time
import warnings
from collections.abc import Sequence
from datetime import date, datetime, timezone
from typing import TYPE_CHECKING, Any, cast
from urllib.parse import quote

from .types import (
    AddressPosition,
    AddressPositionList,
    ArchivedTrades,
    MarketList,
    MarketTrade,
    MarketTradeList,
    OrderBook,
    OrderBookList,
    PriceHistory,
)
from .types import (
    Market as MarketInfo,
)

if TYPE_CHECKING:
    import pandas as pd

    from .client import Client


class Market:
    """Polymarket's data, read with any token."""

    def __init__(self, client: Client) -> None:
        self._client = client

    def search(self, query: str, *, closed: bool = False, limit: int = 20) -> list[MarketInfo]:
        """Markets whose question or event holds query, those still trading unless closed."""
        got = self._client.get("/market-data/search", query=query, closed=closed, limit=limit)
        return cast(MarketList, got)["markets"]

    def market(self, market: str) -> MarketInfo:
        """A market, by its ID, slug or link."""
        return cast(MarketInfo, self._client.get(f"/market-data/markets/{quote(market, safe='')}"))

    def trades(
        self,
        market: str,
        since: datetime | date | str | None = None,
        until: datetime | date | str | None = None,
        *,
        limit: int = 100,
        wait: float = 600.0,
    ) -> list[MarketTrade]:
        """A market's trades, by its condition ID.

        Without since, its latest, the newest first, limit of them.

        With since, all its trades from since to until, the oldest first, from the trade
        archive, which an admin turns on: as far back as it goes, 12 months unless they set
        otherwise, and to until or a minute ago. What the archive does not hold yet, it reads
        from Polymarket, a few minutes for a busy market's year. This waits for it up to wait
        seconds, then returns what is held, with a warning that it is not all of them: call
        again later for the rest. since and until are datetimes, dates or ISO text, like
        "2026-01-01"; without a zone they are UTC.
        """
        if since is None:
            got = self._client.get(
                f"/market-data/markets/{quote(market, safe='')}/trades", limit=limit
            )
            return cast(MarketTradeList, got)["trades"]

        return self._archived(market, since, until, wait)

    def trades_frame(
        self,
        market: str,
        since: datetime | date | str,
        until: datetime | date | str | None = None,
        *,
        wait: float = 600.0,
    ) -> pd.DataFrame:
        """trades from since as a table: a time index, price and size as numbers."""
        from .frames import pandas

        pd_ = pandas()
        trades = self.trades(market, since, until, wait=wait)
        table = pd_.DataFrame.from_records(trades, columns=_TRADE_COLUMNS)
        table["at"] = pd_.to_datetime(table["at"], utc=True)
        table["price"] = table["price"].astype(float)
        table["size"] = table["size"].astype(float)

        return cast("pd.DataFrame", table.set_index("at"))

    def _archived(
        self,
        market: str,
        since: datetime | date | str,
        until: datetime | date | str | None,
        wait: float,
    ) -> list[MarketTrade]:
        """The archive's trades of a market, every page, once it holds them or wait is up."""
        path = f"/market-data/markets/{quote(market, safe='')}/archived-trades"
        window: dict[str, Any] = {"since": _rfc3339(since), "until": _rfc3339(until)}
        deadline = time.monotonic() + max(wait, 0.0)

        while True:
            left = deadline - time.monotonic()
            page = cast(
                ArchivedTrades,
                self._client.get(
                    path, **window, limit=_ARCHIVE_PAGE, wait=int(min(max(left, 0), _MAX_WAIT))
                ),
            )
            # The window the archive served, kept as it is: a minute ago moves on.
            window = {"since": page["since"], "until": page["until"]}
            if page["complete"] or left <= 0 or page.get("failed") or not page["filling"]:
                break

        trades = list(page["trades"])
        cursor = page.get("nextCursor")
        while cursor:
            more = cast(
                ArchivedTrades,
                self._client.get(path, **window, limit=_ARCHIVE_PAGE, cursor=cursor),
            )
            trades.extend(more["trades"])
            cursor = more.get("nextCursor")

        if not page["complete"]:
            held = page.get("heldFrom")
            why = page.get("failed")
            warnings.warn(
                f"the trade archive does not hold all of {market}'s trades yet"
                + (f", only from {held}" if held else "")
                + (f": its fill stopped short, {why}" if why else ": it is still reading them")
                + ". Call again later for the rest.",
                stacklevel=3,
            )

        return trades

    def books(self, tokens: Sequence[str], *, depth: int | None = None) -> list[OrderBook]:
        """The order books of outcome tokens, each to depth levels a side."""
        got = self._client.get("/market-data/books", tokens=",".join(tokens), depth=depth)
        return cast(OrderBookList, got)["books"]

    def history(self, token: str, *, window: str = "1d", limit: int | None = None) -> PriceHistory:
        """An outcome token's prices over a window: 1h, 6h, 1d, 1w or 1m."""
        got = self._client.get(
            f"/market-data/history/{quote(token, safe='')}", window=window, limit=limit
        )
        return cast(PriceHistory, got)

    def history_frame(
        self, token: str, *, window: str = "1d", limit: int | None = None
    ) -> pd.DataFrame:
        """history as a table: a time index, and its price as a number."""
        from .frames import pandas

        pd_ = pandas()
        points = self.history(token, window=window, limit=limit)["points"]
        table = pd_.DataFrame.from_records(points, columns=["at", "price"])
        table["at"] = pd_.to_datetime(table["at"], utc=True)
        table["price"] = table["price"].astype(float)

        return cast("pd.DataFrame", table.set_index("at"))

    def positions(self, address: str, *, limit: int = 100) -> list[AddressPosition]:
        """A trader's open positions, by their address."""
        got = self._client.get(
            f"/market-data/traders/{quote(address, safe='')}/positions", limit=limit
        )
        return cast(AddressPositionList, got)["positions"]


# How many trades a page of the archive gives, and the longest the server waits a request.
_ARCHIVE_PAGE = 10_000
_MAX_WAIT = 30

_TRADE_COLUMNS = ["at", "tokenId", "outcome", "side", "price", "size", "wallet", "txHash"]


def _rfc3339(t: datetime | date | str | None) -> str | None:
    """t as the API takes it, RFC 3339: a date is its midnight, and a time without a zone
    is UTC. Text that is no ISO time goes as it is, for the API to say what is wrong."""
    if t is None:
        return None
    if isinstance(t, str):
        text = t
        try:
            t = datetime.fromisoformat(text.replace("Z", "+00:00"))
        except ValueError:
            return text
    if not isinstance(t, datetime):
        t = datetime(t.year, t.month, t.day)
    if t.tzinfo is None:
        t = t.replace(tzinfo=timezone.utc)
    return t.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")
