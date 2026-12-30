# Place fullchain.pem and privkey.pem here for coturn TLS on port 443.
# Example (replace with a real certificate, e.g. from Let's Encrypt):
#   ln -s /etc/letsencrypt/live/bridge.example.com/fullchain.pem fullchain.pem
#   ln -s /etc/letsencrypt/live/bridge.example.com/privkey.pem privkey.pem
#
# Docker Compose starts coturn as root only to load these files, then drops the
# process to nobody, so privkey.pem can stay chmod 600.
# The certificate must be trusted by browsers and match the TURN_URL hostname
# (turns: uses TLS; a self-signed certificate only works for local testing).
