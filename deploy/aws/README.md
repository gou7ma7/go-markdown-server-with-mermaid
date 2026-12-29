# AWS deployment for the Markdown reader

The application stays in this repository. AWS templates, deployment scripts and origin HTTP protection live under `deploy/aws/`; there is one Go service process.

- `ec2-ipv6.json` / `ec2-ipv6.guard`: existing IPv6 EC2 network, root-disk content and private administration.
- `cloudfront-free.json` / `edge-auth.guard`: existing CloudFront FREE distribution, WAF and browser login/night functions.
- `httpguard/`: origin-key verification before forwarding-IP trust, request limits, bcrypt and application routes.
- `origin-guard.conf`: requires the restricted origin-key file in the AWS service.
- `update-origin-guard.sh`: rolling binary/key configuration update without importing or replacing content. Deploy the CloudFront origin header first. A previous binary is kept only until end-to-end verification.
- `install.sh` / `nas-reader.service`: initial installation using a separate private package and root-disk content. Never put runtime.env, management accounts or origin-key files in Git.
- `operating-hours.json`: existing 07:00 start / 23:00 stop schedules in Asia/Shanghai.
- `NAS-HANDOFF.md`: NAS integration tasks, business synchronization rules and actual architecture.

The website entry comes from deployment configuration (`READER_PUBLIC_HOME_URL`; use `<PUBLIC_HOME_URL>` in examples). CloudFront adds `X-Reader-Origin-Key` from the `origin_key` field of the existing Secrets Manager object using a version-pinned dynamic reference. The Go service reads the matching 256-bit key from `/etc/nas-reader/origin-key` (root:nas-reader, 0640). A missing, incorrect or duplicate header returns 403 before application processing; a valid origin still requires user/API authentication. Values never enter templates or logs.

NAS clients keep HTTPS, Basic authentication and the API write token; they do not receive or add the origin key and do not need AWS CLI SSO. Browser read, management upload, publishing PUT/POST and sync requests share the public HTTPS 443 entry. CloudFront forwards the method, path and body to the existing HTTP 80 IPv6 origin. Origin transport remains HTTP.

Do not run the AWS origin-guard configuration on the physical NAS. A compatible NAS build can use the business sync protocol without the AWS origin key. Historical stack and FREE-bound Web ACL identifiers remain management IDs, not evidence of Cognito or a private origin.
