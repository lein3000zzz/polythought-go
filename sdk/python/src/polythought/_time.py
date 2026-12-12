"""Times as the API takes them."""

from __future__ import annotations

from datetime import date, datetime, timezone


def rfc3339(t: datetime | date | str | None) -> str | None:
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
