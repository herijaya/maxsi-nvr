"""Set the NVR address and the streams available to dashboard cards."""

import voluptuous as vol

from homeassistant.config_entries import ConfigFlow, OptionsFlowWithReload
from homeassistant.helpers.selector import ObjectSelector, TextSelector

from .const import CONF_NVR_URL, CONF_STREAMS, DOMAIN
from .streams import parse_origin, parse_streams


def settings_schema(values=None):
    """Build the setup and options form."""
    values = values or {}
    return vol.Schema(
        {
            vol.Required(
                CONF_NVR_URL,
                description={"suggested_value": values.get(CONF_NVR_URL, "")},
            ): TextSelector(),
            vol.Required(
                CONF_STREAMS,
                description={"suggested_value": values.get(CONF_STREAMS, {})},
            ): ObjectSelector(),
        }
    )


def validate_settings(user_input):
    """Validate each setting without returning the share URLs in errors."""
    errors = {}
    try:
        parse_origin(user_input[CONF_NVR_URL])
    except ValueError:
        errors[CONF_NVR_URL] = "invalid_origin"
    try:
        parse_streams(user_input[CONF_STREAMS])
    except ValueError:
        errors[CONF_STREAMS] = "invalid_streams"
    return errors


class MaxsiConfigFlow(ConfigFlow, domain=DOMAIN):
    """Configure one MAXsi NVR instance."""

    VERSION = 1

    async def async_step_user(self, user_input=None):
        """Accept the NVR address and named stream links."""
        self._async_abort_entries_match()
        errors = validate_settings(user_input) if user_input else {}
        if user_input and not errors:
            return self.async_create_entry(title="MAXsi NVR", data=user_input)
        return self.async_show_form(
            step_id="user", data_schema=settings_schema(user_input), errors=errors
        )

    @staticmethod
    def async_get_options_flow(config_entry):
        """Allow updates to aliases and signed URLs."""
        return MaxsiOptionsFlow()


class MaxsiOptionsFlow(OptionsFlowWithReload):
    """Edit the NVR address and configured aliases."""

    async def async_step_init(self, user_input=None):
        """Replace the stream configuration and reload the integration."""
        errors = validate_settings(user_input) if user_input else {}
        if user_input and not errors:
            return self.async_create_entry(title="", data=user_input)
        values = user_input or self.config_entry.options or self.config_entry.data
        return self.async_show_form(
            step_id="init", data_schema=settings_schema(values), errors=errors
        )
