# Deployment HTTP protection

This package wraps the existing Go reader; it adds no service process or AWS SDK dependency. The server only enables it when `REQUIRE_HTTP_BASIC=1`.

For the AWS origin, `origin-guard.conf` sets `READER_REQUIRE_ORIGIN_KEY=1` and `READER_ORIGIN_KEY_FILE=/etc/nas-reader/origin-key`. Startup fails for a missing, malformed, symlinked or permissive key file. An incorrect or duplicate origin header returns 403 before IP accounting, bcrypt or business routes. The key header is stripped before application handlers.

CloudFront adds `X-Reader-Origin-Key` from a Secrets Manager dynamic reference. NAS callers continue using HTTPS, Basic authentication and the API write token; they must not receive or supply the origin key. The existing CloudFront IPv6 prefix list remains the network filter. HTTP origin transport is unchanged.

Without the origin guard, the forwarding IP header is not trusted. Browsing, management, upload and synchronization code stay in the application; deployment-specific protection is kept under `deploy/aws/`.
