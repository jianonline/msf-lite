# MSF Lite

MSF Lite (`msf`) is a free and open-source, self-hosted management platform for MosDNS and proxy cores (Mihomo / Sing-Box).

The Unraid plugin stores persistent data under `/mnt/user/appdata/msf` by default and exposes a lightweight control page in Unraid to manage the rc service, listen settings, data directory, status, and the link to Open WebUI. The full management interface runs in the separate WebUI.

Online MosDNS, Mihomo, Sing-Box, and Zashboard downloads are installed only after their GitHub release asset SHA-256 digest verifies. Local uploads are accepted for offline use and are marked as user-supplied `local-upload` files.
