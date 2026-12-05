Adapted from WireGuard for Windows v1.1.1, tunnel/firewall (MIT).
Upstream: https://git.zx2c4.com/wireguard-windows/tree/tunnel/firewall?h=v1.1.1

MorphNet uses a dynamic WFP session with endpoint address exceptions rather than
an exemption for the WireGuard service executable. No application-wide bypass
is installed. The rest of the upstream DNS, loopback, DHCP, NDP, TUN and blocking
rules and ABI layout tests are retained. The helper serializes all access.
