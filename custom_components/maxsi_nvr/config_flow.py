"""Connect Home Assistant to the MAXsi NVR relay."""

from aiohttp import ClientError, ClientTimeout
import voluptuous as vol

from homeassistant.config_entries import ConfigFlow, OptionsFlowWithReload
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.selector import TextSelector, TextSelectorConfig, TextSelectorType

from .const import CONF_API_KEY, CONF_NVR_URL, DOMAIN, NVR_STREAMS_PATH
from .streams import API_KEY, parse_origin


def settings_schema(values=None):
    """Build the setup and options form."""
    values = values or {}
    return vol.Schema(
        {
            vol.Required(
                CONF_NVR_URL,
                description={"suggested_value": values.get(CONF_NVR_URL, "")},
            ): TextSelector(),
            vol.Required(CONF_API_KEY): TextSelector(
                TextSelectorConfig(type=TextSelectorType.PASSWORD)
            ),
        }
    )


async def validate_settings(hass, user_input):
    """Verify the integration key against MAXsi without retaining it in errors."""
    try:
        nvr = parse_origin(user_input[CONF_NVR_URL])
    except ValueError:
        return {CONF_NVR_URL: "invalid_origin"}
    key = user_input[CONF_API_KEY].strip()
    if not API_KEY.fullmatch(key):
        return {CONF_API_KEY: "invalid_key"}
    try:
        async with async_get_clientsession(hass).get(
            nvr.with_path(NVR_STREAMS_PATH),
            headers={"Authorization": f"Bearer {key}"},
            allow_redirects=False,
            timeout=ClientTimeout(total=6),
        ) as response:
            if response.status == 401:
                return {CONF_API_KEY: "invalid_key"}
            if response.status == 404:
                return {"base": "unsupported_server"}
            if response.status != 200:
                return {"base": "cannot_connect"}
            data = await response.json()
            if not isinstance(data, dict) or not isinstance(data.get("cameras"), list):
                return {"base": "unsupported_server"}
    except (ClientError, TimeoutError, ValueError):
        return {"base": "cannot_connect"}
    user_input[CONF_API_KEY] = key
    return {}


class MaxsiConfigFlow(ConfigFlow, domain=DOMAIN):
    """Configure one MAXsi NVR instance."""

    VERSION = 1

    async def async_step_user(self, user_input=None):
        """Accept the NVR address and one integration key."""
        self._async_abort_entries_match()
        errors = await validate_settings(self.hass, user_input) if user_input else {}
        if user_input and not errors:
            return self.async_create_entry(title="MAXsi NVR", data=user_input)
        return self.async_show_form(
            step_id="user", data_schema=settings_schema(user_input), errors=errors
        )

    @staticmethod
    def async_get_options_flow(config_entry):
        """Allow changes to the address or API key."""
        return MaxsiOptionsFlow()


class MaxsiOptionsFlow(OptionsFlowWithReload):
    """Edit the NVR connection."""

    async def async_step_init(self, user_input=None):
        """Save the NVR connection and reload the integration."""
        errors = await validate_settings(self.hass, user_input) if user_input else {}
        if user_input and not errors:
            return self.async_create_entry(title="", data=user_input)
        values = user_input or self.config_entry.options or self.config_entry.data
        return self.async_show_form(
            step_id="init", data_schema=settings_schema(values), errors=errors
        )
