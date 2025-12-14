#!/bin/bash
# =============================================================================
# Matomo Receiver Installation Script
# Linux production deployment (systemd)
# =============================================================================
set -e

APP_NAME="matomo-receiver"
INSTALL_DIR="/opt/matomo-receiver"
SERVICE_USER="matomo"
SERVICE_GROUP="matomo"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

log_info() { echo -e "${GREEN}[INFO]${NC} $1"; }
log_warn() { echo -e "${YELLOW}[WARN]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }

# Check root
if [ "$EUID" -ne 0 ]; then
    log_error "Please run as root: sudo $0"
    exit 1
fi

# -----------------------------------------------------------------------------
# 1. Create user and group
# -----------------------------------------------------------------------------
log_info "Creating user and group: $SERVICE_USER"
if ! id "$SERVICE_USER" &>/dev/null; then
    useradd --system --no-create-home --shell /sbin/nologin "$SERVICE_USER"
    log_info "User $SERVICE_USER created"
else
    log_warn "User $SERVICE_USER already exists"
fi

# -----------------------------------------------------------------------------
# 2. Create directory structure
# -----------------------------------------------------------------------------
log_info "Creating directory structure: $INSTALL_DIR"
mkdir -p "$INSTALL_DIR"/{bin,logs,data,config}

# -----------------------------------------------------------------------------
# 3. Copy files
# -----------------------------------------------------------------------------
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"

log_info "Copying binary..."
if [ -f "$PROJECT_DIR/bin/$APP_NAME" ]; then
    cp "$PROJECT_DIR/bin/$APP_NAME" "$INSTALL_DIR/bin/"
elif [ -f "$PROJECT_DIR/server" ]; then
    cp "$PROJECT_DIR/server" "$INSTALL_DIR/bin/$APP_NAME"
else
    log_error "Binary not found. Run 'make build' first."
    exit 1
fi
chmod +x "$INSTALL_DIR/bin/$APP_NAME"

log_info "Copying GeoIP database..."
if [ -f "$PROJECT_DIR/data/GeoLite2-City.mmdb" ]; then
    cp "$PROJECT_DIR/data/GeoLite2-City.mmdb" "$INSTALL_DIR/data/"
else
    log_warn "GeoIP database not found. Run 'make geoip' or download manually."
fi

log_info "Copying configuration template..."
if [ ! -f "$INSTALL_DIR/.env" ]; then
    cp "$PROJECT_DIR/env.example" "$INSTALL_DIR/.env"
    log_warn "Please edit $INSTALL_DIR/.env with your settings!"
else
    log_warn ".env already exists, skipping"
fi

# -----------------------------------------------------------------------------
# 4. Set permissions
# -----------------------------------------------------------------------------
log_info "Setting permissions..."
chown -R "$SERVICE_USER:$SERVICE_GROUP" "$INSTALL_DIR"
chmod 750 "$INSTALL_DIR"
chmod 640 "$INSTALL_DIR/.env"
chmod 755 "$INSTALL_DIR/bin/$APP_NAME"

# -----------------------------------------------------------------------------
# 5. Install systemd service
# -----------------------------------------------------------------------------
log_info "Installing systemd service..."
cp "$SCRIPT_DIR/systemd/matomo-receiver.service" /etc/systemd/system/
systemctl daemon-reload

# -----------------------------------------------------------------------------
# 6. Install logrotate
# -----------------------------------------------------------------------------
log_info "Installing logrotate configuration..."
cp "$SCRIPT_DIR/systemd/matomo-receiver.logrotate" /etc/logrotate.d/matomo-receiver

# -----------------------------------------------------------------------------
# 7. Configure journald (optional, for 7-day log retention)
# -----------------------------------------------------------------------------
log_info "Configuring journald log retention..."
mkdir -p /etc/systemd/journald.conf.d/
cat > /etc/systemd/journald.conf.d/matomo-receiver.conf << 'EOF'
[Journal]
MaxRetentionSec=7day
SystemMaxUse=1G
EOF
systemctl restart systemd-journald

# -----------------------------------------------------------------------------
# 8. Enable auto-start
# -----------------------------------------------------------------------------
log_info "Enabling auto-start on boot..."
systemctl enable matomo-receiver.service

# -----------------------------------------------------------------------------
# Done
# -----------------------------------------------------------------------------
echo ""
log_info "============================================"
log_info "Installation complete!"
log_info "============================================"
echo ""
echo "Directory: $INSTALL_DIR"
echo ""
echo "Next steps:"
echo "  1. Edit configuration:  sudo vim $INSTALL_DIR/.env"
echo "  2. Start service:       sudo systemctl start matomo-receiver"
echo "  3. Check status:        sudo systemctl status matomo-receiver"
echo "  4. View logs:           sudo journalctl -u matomo-receiver -f"
echo ""
echo "Commands:"
echo "  systemctl start matomo-receiver    # Start"
echo "  systemctl stop matomo-receiver     # Stop"
echo "  systemctl restart matomo-receiver  # Restart"
echo "  systemctl status matomo-receiver   # Status"
echo "  journalctl -u matomo-receiver -f   # Follow logs"
echo "  journalctl -u matomo-receiver --since '1 hour ago'  # Recent logs"
echo ""
