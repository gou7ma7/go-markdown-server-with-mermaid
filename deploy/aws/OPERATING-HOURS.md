# Daily operating hours and maintenance page

The nas-reader-hours-20261202 stack in ap-south-1 keeps the same EC2 i-07cfaf97f721c7482. Both schedules remain ENABLED: cron(0 23 * * ? *) stops it; cron(0 7 * * ? *) starts it. Timezone is Asia/Shanghai, FlexibleTimeWindow OFF. Trigger precision is one minute; service readiness can take a few minutes.

The existing LIVE viewer-request CloudFront Function returns friendly HTML at night, or JSON 503 scheduled_shutdown + Retry-After for /api/. It does not contact the origin during 23:00-07:00. The function keeps login/cookie validation by day and no longer emits emergency-stop rejection logs. The distribution stays enabled; CloudFront FREE covers these edge responses.

NAS synchronization must run while AWS is online, e.g. 21:30 or after startup at 07:10. Those are recommendations, not changes made on the physical NAS. Preserve pending work when receiving 503/timeouts; never treat an unavailable peer as an empty manifest.

Normal stop/start preserves the encrypted root disk, content and identity. Root and content now share one 8 GiB disk. Stop/start is different from termination; replacing/terminating the instance can lose root-disk data. No backup schedule is installed.

The role is scoped to this instance's start/stop and its failure queue. There is no Lambda, paid alarm, custom metric or customer-managed log KMS key for these schedules. AWS performs the schedules independently of the user's laptop and CLI session.

Only starting the instance manually at night does not bypass the time-based edge page. For a temporary operating-window change, update both schedules and the edge logic. Validation covers time boundaries and startup; first official daily execution must be distinguished from configuration checks.

The window is configured and verified as 07:00-23:00 Asia/Shanghai. NAS-side `SYNC_REMOTE_OPEN=07:00`, `SYNC_REMOTE_CLOSE=23:00`, and a readiness delay such as `SYNC_REMOTE_READY_DELAY=10m` should match if the NAS is to use the expanded window. This deployment does not change the physical NAS configuration.
