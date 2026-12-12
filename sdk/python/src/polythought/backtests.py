"""Your backtests: a saved workflow replayed over a past period on a simulated clock,
changing nothing real, and the report of what it came to."""

from __future__ import annotations

import builtins
import csv
import io
import time
from collections.abc import Callable, Mapping
from datetime import date, datetime
from decimal import Decimal
from typing import TYPE_CHECKING, Any, TypeAlias, cast
from urllib.parse import quote

from ._time import rfc3339
from .types import (
    Backtest,
    BacktestComparison,
    BacktestReport,
    Dataset,
    Execution,
)

if TYPE_CHECKING:
    import pandas as pd

    from .client import Client

# A backtest as start, get or list gave it, or its ID with workflow= beside it.
BacktestRef: TypeAlias = "Mapping[str, Any] | str"

# The statuses a backtest ends in.
ENDED = frozenset({"succeeded", "failed", "cancelled"})

# How often wait reads a backtest again: a running one keeps how far it came every two
# seconds.
_POLL = 2.0

# What each table's columns hold, past text: times, numbers, and yes or no.
_TIMES = {"opened", "closed", "at"}
_NUMBERS = {
    "bought",
    "sold",
    "cost",
    "proceeds",
    "fees",
    "held",
    "value",
    "pnl",
    "cash",
    "equity",
    "normalized",
    "price",
    "shares",
    "dollars",
    "filled_shares",
    "filled_dollars",
}
_BOOLS = {"open"}

# The characters a CSV's text may not start with, lest a spreadsheet take it for a formula:
# such text comes with a ' before it.
_FORMULA = ("=", "+", "-", "@", "\t", "\r")


def _ids(backtest: BacktestRef, workflow: str | None) -> tuple[str, str]:
    """The workflow's ID and the backtest's, from a backtest or its ID and workflow."""
    if isinstance(backtest, str):
        if not workflow:
            raise ValueError(
                "a backtest's ID needs its workflow's: pass workflow=, "
                "or the backtest as start, get or list gave it"
            )
        return workflow, backtest

    return str(backtest["workflowId"]), str(backtest["id"])


def _path(workflow: str, backtest: str, *rest: str) -> str:
    return "/".join(
        ["/workflows", quote(workflow, safe=""), "backtests", quote(backtest, safe=""), *rest]
    )


def _cell(text: str) -> str | None:
    """A CSV's cell as it was: None for an empty one, and text kept from a spreadsheet's
    formulas as written."""
    if text == "":
        return None
    if len(text) > 1 and text[0] == "'" and text[1] in _FORMULA:
        return text[1:]
    return text


class Backtests:
    """Your backtests: read with any token, started and cancelled with one that may build,
    saved as datasets with one that may write datasets."""

    def __init__(self, client: Client) -> None:
        self._client = client

    def start(
        self,
        workflow: str,
        since: datetime | date | str,
        until: datetime | date | str,
        *,
        cash: float | int | str | Decimal | None = None,
        version: int | None = None,
    ) -> Backtest:
        """Backtests a workflow as saved, from since up to until, which is no later than now.

        It is queued and runs on the server, one of yours at a time: this returns it at
        once, waiting its turn. wait waits for its end. cash is what its paper account
        starts with, in dollars; without it, what a paper account starts with. version, the
        one you read the workflow at, refuses it if a change was saved since. Dates are
        their midnight, and times without a zone UTC.
        """
        body: dict[str, Any] = {"from": rfc3339(since), "to": rfc3339(until)}
        if cash is not None:
            body["cash"] = str(cash)
        if version is not None:
            body["version"] = version

        resp = self._client.request(
            "POST", f"/workflows/{quote(workflow, safe='')}/backtests", body=body
        )
        return cast(Backtest, resp.json())

    def get(self, backtest: BacktestRef, *, workflow: str | None = None) -> Backtest:
        """A backtest as it stands: its status, progress, and its summary so far."""
        return cast(Backtest, self._client.get(_path(*_ids(backtest, workflow))))

    def wait(
        self,
        backtest: BacktestRef,
        *,
        workflow: str | None = None,
        timeout: float | None = 3600.0,
        poll: float = _POLL,
        progress: Callable[[Backtest], object] | None = None,
    ) -> Backtest:
        """Waits for a backtest to end, reading it every poll seconds, and gives it as it
        ended: succeeded, failed or cancelled, which its status says.

        progress, given, is called with it each time it is read, ended or not: to print its
        progress["percent"], say. Past timeout seconds, it raises TimeoutError; the backtest
        runs on. None waits as long as it takes.
        """
        wf, bid = _ids(backtest, workflow)
        deadline = None if timeout is None else time.monotonic() + timeout

        while True:
            got = self.get(bid, workflow=wf)
            if progress is not None:
                progress(got)
            if got["status"] in ENDED:
                return got

            left = None if deadline is None else deadline - time.monotonic()
            if left is not None and left <= 0:
                raise TimeoutError(
                    f"backtest {bid} is {got['status']}, "
                    f"{got['progress']['percent']}% through, after {timeout} seconds"
                )

            time.sleep(poll if left is None else max(min(poll, left), 0))

    def report(self, backtest: BacktestRef, *, workflow: str | None = None) -> BacktestReport:
        """The backtest with what it came to: its report once it ended, with every trade,
        and its equity curve so far."""
        return cast(BacktestReport, self._client.get(_path(*_ids(backtest, workflow), "report")))

    def list(self, *, workflow: str | None = None, limit: int = 100) -> builtins.list[Backtest]:
        """Your backtests, of every workflow or one, the newest first."""
        path = (
            "/backtests" if workflow is None else f"/workflows/{quote(workflow, safe='')}/backtests"
        )
        return [cast(Backtest, b) for b in self._client._pages(path, "backtests", limit, {})]

    def runs(
        self,
        backtest: BacktestRef,
        *,
        workflow: str | None = None,
        outcome: str | None = None,
        since: datetime | date | str | None = None,
        until: datetime | date | str | None = None,
        limit: int = 100,
    ) -> builtins.list[Execution]:
        """A backtest's runs, the latest first, each started at its simulated time: those
        that ended in outcome, succeeded, failed, cancelled or skipped, and that started
        from since to before until, when given."""
        params = {"outcome": outcome, "from": rfc3339(since), "to": rfc3339(until)}
        pages = self._client._pages(
            _path(*_ids(backtest, workflow), "runs"), "executions", limit, params
        )
        return [cast(Execution, e) for e in pages]

    def compare(self, a: BacktestRef, b: BacktestRef) -> BacktestComparison:
        """Two of your backtests side by side, of one workflow or two: each one's report,
        without its trades, and its equity curve, and what they differ in."""
        ids = [x if isinstance(x, str) else str(x["id"]) for x in (a, b)]
        return cast(BacktestComparison, self._client.get("/backtests/compare", a=ids[0], b=ids[1]))

    def cancel(self, backtest: BacktestRef, *, workflow: str | None = None) -> Backtest:
        """Cancels a backtest that waits or runs: one waiting never starts, one running
        stops where it is, keeping what it came to so far."""
        resp = self._client.request("POST", _path(*_ids(backtest, workflow), "cancel"))
        return cast(Backtest, resp.json())

    def save_dataset(
        self, backtest: BacktestRef, table: str, name: str, *, workflow: str | None = None
    ) -> Dataset:
        """Saves an ended backtest's trades or equity curve, table "trades" or "equity", as a
        new dataset of yours named name, its columns those of the tables here."""
        resp = self._client.request(
            "POST",
            _path(*_ids(backtest, workflow), "dataset"),
            body={"table": table, "name": name},
        )
        return cast(Dataset, resp.json())

    def table(
        self, backtest: BacktestRef, name: str, *, workflow: str | None = None
    ) -> builtins.list[dict[str, str | None]]:
        """One of a backtest's tables, "trades", "equity" or "orders", as its CSV has it: a
        dict a row, by column, each value text, None for none."""
        return self._table(backtest, name, workflow)[1]

    def trades(
        self, backtest: BacktestRef, *, workflow: str | None = None
    ) -> builtins.list[dict[str, str | None]]:
        """Its trades, the first opened first, once it ended: a trade is a position in one
        outcome, from the buy that opened it to the sale or payout that closed it."""
        return self.table(backtest, "trades", workflow=workflow)

    def equity(
        self, backtest: BacktestRef, *, workflow: str | None = None
    ) -> builtins.list[dict[str, str | None]]:
        """Its equity curve so far, the oldest first: cash, equity, and equity over the
        starting cash, normalized."""
        return self.table(backtest, "equity", workflow=workflow)

    def orders(
        self, backtest: BacktestRef, *, workflow: str | None = None
    ) -> builtins.list[dict[str, str | None]]:
        """Its orders, the oldest first, once it ended, its payouts as orders of type
        SETTLE: at most 20,000."""
        return self.table(backtest, "orders", workflow=workflow)

    def frame(
        self, backtest: BacktestRef, name: str, *, workflow: str | None = None
    ) -> pd.DataFrame:
        """table as a DataFrame: times as UTC times, sums as numbers, open as a bool, and
        the equity curve indexed by its time."""
        from .frames import pandas

        pd_ = pandas()
        columns, rows = self._table(backtest, name, workflow)
        table = pd_.DataFrame.from_records(rows, columns=columns)

        for col in columns:
            if col in _TIMES:
                table[col] = pd_.to_datetime(table[col], utc=True)
            elif col in _NUMBERS:
                table[col] = pd_.to_numeric(table[col])
            elif col in _BOOLS:
                table[col] = table[col] == "true"

        if name == "equity":
            table = table.set_index("at")

        return cast("pd.DataFrame", table)

    def trades_frame(self, backtest: BacktestRef, *, workflow: str | None = None) -> pd.DataFrame:
        """trades as a DataFrame."""
        return self.frame(backtest, "trades", workflow=workflow)

    def equity_frame(self, backtest: BacktestRef, *, workflow: str | None = None) -> pd.DataFrame:
        """equity as a DataFrame, indexed by time."""
        return self.frame(backtest, "equity", workflow=workflow)

    def orders_frame(self, backtest: BacktestRef, *, workflow: str | None = None) -> pd.DataFrame:
        """orders as a DataFrame."""
        return self.frame(backtest, "orders", workflow=workflow)

    def _table(
        self, backtest: BacktestRef, name: str, workflow: str | None
    ) -> tuple[builtins.list[str], builtins.list[dict[str, str | None]]]:
        """A table's columns and rows, from its CSV."""
        text = self._client.request("GET", _path(*_ids(backtest, workflow), "csv", name)).text
        reader = csv.reader(io.StringIO(text))
        columns = next(reader, [])
        rows = [
            {col: _cell(v) for col, v in zip(columns, row, strict=True)} for row in reader if row
        ]
        return columns, rows
