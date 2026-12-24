import base64
import binascii
import re
from ipaddress import IPv4Address, IPv6Address, ip_address

ENDPOINT_PORT = 51820
_HOST_LABEL = r"[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?"
_HOSTNAME = re.compile(rf"{_HOST_LABEL}(?:\.{_HOST_LABEL})+")


class WireGuardValueError(ValueError):
    pass


def validate_key(value: str) -> None:
    try:
        decoded = base64.b64decode(value, validate=True)
    except (binascii.Error, ValueError) as error:
        raise WireGuardValueError("key must be a base64-encoded 32-byte value") from error
    if len(decoded) != 32:
        raise WireGuardValueError("key must be a base64-encoded 32-byte value")


def parse_address(value: str) -> IPv4Address | IPv6Address:
    address = ip_address(value.strip())
    if isinstance(address, IPv6Address) and address.scope_id is not None:
        if not re.fullmatch(r"[\w.-]+", address.scope_id, re.ASCII):
            raise WireGuardValueError("invalid IPv6 scope identifier")
    return address


def validate_endpoint(value: str) -> None:
    _format_endpoint(value)


def _format_endpoint(value: str) -> str:
    endpoint = value.strip()
    if not endpoint:
        raise WireGuardValueError("endpoint is empty")
    if ":" in endpoint:
        try:
            address = parse_address(endpoint)
        except ValueError as error:
            raise WireGuardValueError("endpoint IPv6 address is invalid") from error
        return f"[{address.compressed}]"
    if len(endpoint) > 253 or _HOSTNAME.fullmatch(endpoint) is None:
        raise WireGuardValueError("endpoint hostname is invalid")
    return endpoint


class ConfigTemplate:
    def __init__(self, private_key: str, dns: str, keepalive: int) -> None:
        try:
            validate_key(private_key)
        except WireGuardValueError as error:
            raise WireGuardValueError(f"invalid private key: {error}") from error

        try:
            dns_address = parse_address(dns)
        except ValueError as error:
            raise WireGuardValueError("invalid DNS address") from error
        if keepalive < 0 or keepalive > 65535:
            raise WireGuardValueError("keepalive must be between 0 and 65535 seconds")

        self._prefix = (
            f"[Interface]\nPrivateKey = {private_key}\n"
            f"Address = 10.5.0.2/16\nDNS = {dns_address.compressed}\n\n"
            "[Peer]\nPublicKey = "
        )
        self._suffix = f":{ENDPOINT_PORT}\nPersistentKeepalive = {keepalive}\n"

    def render(self, public_key: str, endpoint: str) -> bytes:
        try:
            validate_key(public_key)
        except WireGuardValueError as error:
            raise WireGuardValueError(f"invalid public key: {error}") from error

        try:
            host = _format_endpoint(endpoint)
        except WireGuardValueError as error:
            raise WireGuardValueError(f"invalid endpoint: {error}") from error

        return (
            f"{self._prefix}{public_key}\nAllowedIPs = 0.0.0.0/0, ::/0\n"
            f"Endpoint = {host}{self._suffix}"
        ).encode()


def build_config(
    private_key: str,
    public_key: str,
    endpoint: str,
    dns: str,
    keepalive: int,
) -> bytes:
    return ConfigTemplate(private_key, dns, keepalive).render(public_key, endpoint)
