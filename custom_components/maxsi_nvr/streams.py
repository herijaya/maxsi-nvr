"""Parse MAXsi NVR origins and signed stream links."""

from dataclasses import dataclass, field
import re
from urllib.parse import parse_qs, urlsplit

from yarl import URL

STREAM_NAME = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,70}")
WATCH_PATH = re.compile(r"/watch/([a-z0-9][a-z0-9_-]{0,63})/(?:auto|webrtc|mse)")
SHARE_KEY = re.compile(r"[a-f0-9]{32}")
API_KEY = re.compile(r"[a-f0-9]{64}")


@dataclass(frozen=True)
class Stream:
    """A named stream granted by MAXsi NVR."""

    camera: str
    source: str
    key: str = field(repr=False)

    def media_url(self, origin: URL, resource: str) -> URL:
        """Route media through the configured NVR host."""
        return origin.with_path(f"/stream/{self.camera}/{resource}").with_query(
            key=self.key, source=self.source
        )


def parse_origin(value: str) -> URL:
    """Allow an HTTP or HTTPS origin with no credentials or subpath."""
    url = URL(value.strip())
    if (
        url.scheme not in ("http", "https")
        or not url.host
        or url.user is not None
        or url.path != "/"
        or url.query_string
        or url.fragment
    ):
        raise ValueError("invalid_origin")
    return url.origin()


def parse_streams(value: object) -> dict[str, Stream]:
    """Parse a mapping of card stream names to signed NVR watch URLs."""
    if not isinstance(value, dict) or not value:
        raise ValueError("invalid_streams")
    streams = {}
    try:
        for name, link in value.items():
            if not isinstance(name, str) or not STREAM_NAME.fullmatch(name):
                raise ValueError
            if not isinstance(link, str):
                raise ValueError
            url = urlsplit(link.strip())
            match = WATCH_PATH.fullmatch(url.path)
            query = parse_qs(url.query)
            key = query.get("key", [""])[0]
            source = query.get("source", ["live"])[0]
            if (
                url.scheme not in ("http", "https")
                or not url.hostname
                or url.username is not None
                or not match
                or not SHARE_KEY.fullmatch(key)
                or source not in ("live", "record")
            ):
                raise ValueError
            streams[name] = Stream(match[1], source, key)
    except ValueError:
        raise ValueError("invalid_streams") from None
    return streams
