"""Serve the MAXsi NVR dashboard card and authenticated media."""

from pathlib import Path
import re

from aiohttp import ClientError, ClientTimeout, web

from homeassistant.components.http import HomeAssistantView, StaticPathConfig
from homeassistant.components.lovelace import LOVELACE_DATA
from homeassistant.components.lovelace.resources import ResourceStorageCollection
from homeassistant.helpers.aiohttp_client import async_get_clientsession

from .const import ASSETS_URL, CONF_API_KEY, CONF_NVR_URL, CONF_STREAMS, DOMAIN, NVR_STREAMS_PATH
from .streams import STREAM_NAME, parse_origin, parse_streams

MAX_SDP = 64 * 1024
MAX_PLAYLIST = 1024 * 1024
SEGMENT = re.compile(r"seg-[0-9]+\.m4s")
DETECTION_ID = re.compile(r"[0-9a-f]{32}")
DETECTION_FILTERS = ("camera", "class", "from", "until", "before", "before_id")
PLAYLIST_QUERY = re.compile(rb'(init\.mp4|seg-[0-9]+\.m4s)\?[^"\r\n]*')
PRIVATE_HEADERS = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"}
CARD_URL = f"{ASSETS_URL}/maxsi-nvr-card.js"
CARD_RESOURCE = f"{CARD_URL}?v=0.2.13"


async def async_setup(hass, _config):
    """Register the card assets and the authenticated media endpoint."""
    assets = Path(__file__).parent / "frontend"
    await hass.http.async_register_static_paths(
        [StaticPathConfig(ASSETS_URL, str(assets), False)]
    )
    hass.http.register_view(MaxsiMediaView(hass))
    hass.http.register_view(MaxsiDetectionView(hass))
    return True


async def async_setup_entry(hass, entry):
    """Load one explicitly configured NVR connection."""
    settings = entry.options or entry.data
    resources = hass.data[LOVELACE_DATA].resources
    if isinstance(resources, ResourceStorageCollection):
        await resources.async_get_info()
        match = next(
            (item for item in resources.async_items() if item["url"].split("?", 1)[0] == CARD_URL),
            None,
        )
        if match is None:
            await resources.async_create_item({"res_type": "module", "url": CARD_RESOURCE})
        elif match["url"] != CARD_RESOURCE or match["type"] != "module":
            await resources.async_update_item(
                match["id"], {"res_type": "module", "url": CARD_RESOURCE}
            )
    key = settings.get(CONF_API_KEY)
    hass.data[DOMAIN] = (
        parse_origin(settings[CONF_NVR_URL]),
        key,
        {} if key else parse_streams(settings[CONF_STREAMS]),
    )
    return True


async def async_unload_entry(hass, _entry):
    """Stop serving streams when this integration is unloaded."""
    hass.data.pop(DOMAIN, None)
    return True


async def async_remove_entry(hass, _entry):
    """Remove the automatically managed resource when deleting the integration."""
    resources = hass.data[LOVELACE_DATA].resources
    if isinstance(resources, ResourceStorageCollection):
        await resources.async_get_info()
        for item in resources.async_items():
            if item["url"].split("?", 1)[0] == CARD_URL:
                await resources.async_delete_item(item["id"])


def failure(status, message, extra=None):
    """Return a safe error without exposing the signed upstream URL."""
    return web.json_response(
        {"error": message, **(extra or {})}, status=status, headers=PRIVATE_HEADERS
    )


async def stream_response(request, upstream, headers):
    """Relay an existing media response without retaining it on Home Assistant."""
    if upstream.status == 204:
        return web.Response(status=204, headers=PRIVATE_HEADERS)
    response = web.StreamResponse(status=upstream.status, headers=headers)
    await response.prepare(request)
    try:
        async for chunk in upstream.content.iter_chunked(64 * 1024):
            await response.write(chunk)
    except (ClientError, TimeoutError, ConnectionError):
        response.force_close()
    return response


class MaxsiDetectionView(HomeAssistantView):
    """Read the camera catalog, detection history, and saved snapshots."""

    url = "/api/maxsi_nvr/detections"
    extra_urls = [
        "/api/maxsi_nvr/cameras",
        "/api/maxsi_nvr/detections/cameras",
        "/api/maxsi_nvr/detections/{event}/image",
    ]
    name = "api:maxsi_nvr:detections"
    requires_auth = True

    def __init__(self, hass):
        self.hass = hass

    async def get(self, request, event=None):
        settings = self.hass.data.get(DOMAIN)
        if not settings or not settings[1]:
            return failure(503, "Configure MAXsi NVR with its integration key.")
        origin, key, _ = settings
        query = {}
        path = "/api/home-assistant/detections"
        if event is not None:
            if not DETECTION_ID.fullmatch(event):
                return failure(404, "Detection not found.")
            path += f"/{event}/image"
        elif request.path.endswith("/cameras"):
            path = NVR_STREAMS_PATH
        else:
            query = {name: request.query[name] for name in DETECTION_FILTERS if name in request.query}
            if any(len(value) > 128 for value in query.values()):
                return failure(400, "Detection filter is invalid.")
            query["limit"] = "12"
        client = async_get_clientsession(self.hass)
        try:
            async with client.get(
                origin.with_path(path).with_query(query),
                headers={"Authorization": f"Bearer {key}"},
                allow_redirects=False,
                timeout=ClientTimeout(total=12),
            ) as upstream:
                if upstream.status == 404:
                    return failure(404, "MAXsi NVR data is unavailable.")
                if upstream.status != 200:
                    return failure(502, "MAXsi NVR could not return the requested data.")
                content_type = "image/jpeg" if event is not None else "application/json"
                if upstream.content_type != content_type:
                    return failure(502, "MAXsi NVR returned an unexpected response.")
                return await stream_response(
                    request, upstream, PRIVATE_HEADERS | {"Content-Type": content_type}
                )
        except (ClientError, TimeoutError, ValueError):
            return failure(502, "Could not connect to MAXsi NVR.")


class MaxsiMediaView(HomeAssistantView):
    """Proxy named streams for authenticated Home Assistant users."""

    url = "/api/maxsi_nvr/stream/{name}/{resource}"
    name = "api:maxsi_nvr:stream"
    requires_auth = True

    def __init__(self, hass):
        self.hass = hass

    async def get(self, request, name, resource):
        """Fetch progressive MP4, an MSE fragment, or a JPEG preview."""
        return await self._serve(request, name, resource)

    async def post(self, request, name, resource):
        """Exchange a WebRTC SDP offer with the NVR relay."""
        return await self._serve(request, name, resource)

    async def _serve(self, request, name, resource):
        settings = self.hass.data.get(DOMAIN)
        if not settings:
            return failure(503, "Set up the MAXsi NVR integration first.")
        origin, key, streams = settings
        if not STREAM_NAME.fullmatch(name):
            return failure(404, "Stream name is invalid.")
        if resource == "whep" and request.method == "POST":
            if request.content_type != "application/sdp":
                return failure(415, "Expected a WebRTC offer.")
            offer = bytearray()
            async for chunk in request.content.iter_chunked(8192):
                offer.extend(chunk)
                if len(offer) > MAX_SDP:
                    return failure(413, "WebRTC offer is too large.")
            body = bytes(offer)
            headers = {"Content-Type": "application/sdp"}
        elif request.method == "GET" and (
            resource in ("live.mp4", "index.m3u8", "init.mp4", "frame.jpg") or SEGMENT.fullmatch(resource)
        ):
            body = None
            headers = {}
        else:
            return failure(404, "Media resource not found.")

        if key:
            upstream_url = origin.with_path(f"{NVR_STREAMS_PATH}/{name}/{resource}")
            headers["Authorization"] = f"Bearer {key}"
        else:
            stream = streams.get(name)
            if stream is None or resource == "frame.jpg":
                return failure(404, "Stream name is missing from MAXsi NVR settings.")
            upstream_url = stream.media_url(origin, resource)
        client = async_get_clientsession(self.hass)
        try:
            upstream = await client.request(
                request.method,
                upstream_url,
                data=body,
                headers=headers,
                allow_redirects=False,
                timeout=(
                    ClientTimeout(total=None, sock_connect=5, sock_read=20)
                    if resource == "live.mp4"
                    else ClientTimeout(total=20)
                ),
            )
        except (ClientError, TimeoutError, ValueError):
            return failure(502, "Could not connect to the MAXsi NVR relay.")

        async with upstream:
            if 300 <= upstream.status < 400:
                return failure(502, "MAXsi NVR unexpectedly redirected the request.")
            if upstream.status >= 400:
                return await self._upstream_error(upstream)
            response_headers = PRIVATE_HEADERS | {"Content-Type": upstream.content_type}
            if resource == "live.mp4":
                if upstream.content_type != "video/mp4":
                    return failure(502, "MAXsi NVR returned an unexpected live media type.")
                response_headers["X-Accel-Buffering"] = "no"
            if resource == "whep" and upstream.headers.get("X-Maxsi-Audio") == "mse":
                response_headers["X-Maxsi-Audio"] = "mse"
            if resource in ("index.m3u8", "whep"):
                limit = MAX_PLAYLIST if resource == "index.m3u8" else MAX_SDP
                content = bytearray()
                try:
                    async for chunk in upstream.content.iter_chunked(8192):
                        content.extend(chunk)
                        if len(content) > limit:
                            return failure(502, "MAXsi NVR returned an oversized response.")
                except (ClientError, TimeoutError):
                    return failure(502, "MAXsi NVR stopped sending its response.")
                if resource == "index.m3u8":
                    content = PLAYLIST_QUERY.sub(rb"\1", content)
                return web.Response(
                    body=bytes(content), status=upstream.status, headers=response_headers
                )
            return await stream_response(request, upstream, response_headers)

    async def _upstream_error(self, upstream):
        status = upstream.status
        message = {
            401: "The Home Assistant integration key is invalid. Update it in the integration settings.",
            403: "MAXsi NVR denied the stream link.",
            404: "The MAXsi NVR link is no longer valid.",
            409: "Enable this Live or Record stream in MAXsi NVR.",
        }.get(status, "MAXsi NVR could not play this stream.")
        try:
            data = await upstream.json()
        except (ClientError, ValueError, TimeoutError):
            return failure(status, message)
        if isinstance(data, dict) and data.get("live_retry") is True:
            retry = data.get("retry_in")
            return failure(
                status,
                "Camera offline.",
                {
                    "live_retry": True,
                    "stopped": data.get("stopped") is True,
                    "retry_in": retry if type(retry) is int and 0 < retry <= 3600 else 0,
                },
            )
        return failure(status, message)
