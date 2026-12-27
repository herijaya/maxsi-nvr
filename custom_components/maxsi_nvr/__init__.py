"""Serve the MAXsi NVR dashboard card and authenticated media."""

from pathlib import Path
import re

from aiohttp import ClientError, ClientTimeout, web

from homeassistant.components.http import HomeAssistantView, StaticPathConfig
from homeassistant.components.http.const import KEY_HASS_USER
from homeassistant.components.lovelace import LOVELACE_DATA
from homeassistant.components.lovelace.resources import ResourceStorageCollection
from homeassistant.helpers.aiohttp_client import async_get_clientsession

from .const import ASSETS_URL, CONF_NVR_URL, CONF_STREAMS, DOMAIN
from .streams import parse_origin, parse_streams

MAX_SDP = 64 * 1024
MAX_PLAYLIST = 1024 * 1024
SEGMENT = re.compile(r"seg-[0-9]+\.m4s")
PLAYLIST_QUERY = re.compile(rb'(init\.mp4|seg-[0-9]+\.m4s)\?[^"\r\n]*')
PRIVATE_HEADERS = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"}
CARD_URL = f"{ASSETS_URL}/maxsi-nvr-card.js"


async def async_setup(hass, _config):
    """Register the card assets and the authenticated media endpoint."""
    assets = Path(__file__).parent / "frontend"
    await hass.http.async_register_static_paths(
        [StaticPathConfig(ASSETS_URL, str(assets), False)]
    )
    hass.http.register_view(MaxsiMediaView(hass))
    return True


async def async_setup_entry(hass, entry):
    """Load one explicitly configured NVR connection."""
    settings = entry.options or entry.data
    resources = hass.data[LOVELACE_DATA].resources
    if isinstance(resources, ResourceStorageCollection):
        await resources.async_get_info()
        if not any(item["url"].split("?", 1)[0] == CARD_URL for item in resources.async_items()):
            await resources.async_create_item({"res_type": "module", "url": CARD_URL})
    hass.data[DOMAIN] = (
        parse_origin(settings[CONF_NVR_URL]),
        parse_streams(settings[CONF_STREAMS]),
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


class MaxsiMediaView(HomeAssistantView):
    """Proxy only the media of explicitly named streams for HA administrators."""

    url = "/api/maxsi_nvr/stream/{name}/{resource}"
    name = "api:maxsi_nvr:stream"
    requires_auth = True

    def __init__(self, hass):
        self.hass = hass

    async def get(self, request, name, resource):
        """Fetch an MSE playlist or fragment."""
        return await self._serve(request, name, resource)

    async def post(self, request, name, resource):
        """Exchange a WebRTC SDP offer with the NVR relay."""
        return await self._serve(request, name, resource)

    async def _serve(self, request, name, resource):
        if not request[KEY_HASS_USER].is_admin:
            return failure(403, "MAXsi NVR streams require a Home Assistant administrator.")
        settings = self.hass.data.get(DOMAIN)
        if not settings:
            return failure(503, "Set up the MAXsi NVR integration first.")
        origin, streams = settings
        stream = streams.get(name)
        if stream is None:
            return failure(404, "Stream name is missing from MAXsi NVR settings.")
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
            resource in ("index.m3u8", "init.mp4") or SEGMENT.fullmatch(resource)
        ):
            body = None
            headers = {}
        else:
            return failure(404, "Media resource not found.")

        client = async_get_clientsession(self.hass)
        try:
            upstream = await client.request(
                request.method,
                stream.media_url(origin, resource),
                data=body,
                headers=headers,
                allow_redirects=False,
                timeout=ClientTimeout(total=20),
            )
        except (ClientError, TimeoutError, ValueError):
            return failure(502, "Could not connect to the MAXsi NVR relay.")

        async with upstream:
            if 300 <= upstream.status < 400:
                return failure(502, "MAXsi NVR unexpectedly redirected the request.")
            if upstream.status >= 400:
                return await self._upstream_error(upstream)
            response_headers = PRIVATE_HEADERS | {"Content-Type": upstream.content_type}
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
            response = web.StreamResponse(status=upstream.status, headers=response_headers)
            await response.prepare(request)
            try:
                async for chunk in upstream.content.iter_chunked(64 * 1024):
                    await response.write(chunk)
            except (ClientError, TimeoutError, ConnectionError):
                response.force_close()
            return response

    async def _upstream_error(self, upstream):
        status = upstream.status
        message = {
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
