#!/bin/bash
# Matomo Receiver Uninstallation Script
set -e

APP_NAME="matomo-receiver"
INSTALL_DIR="/opt/matomo-receiver"
SERVICE_USER="matomo"

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

log_info() { echo -e "${GREEN}[INFO]${NC} $1"; }
log_warn() { echo -e "${YELLOW}[WARN]${NC} $1"; }

if [ "$EUID" -ne 0 ]; then
    echo -e "${RED}[ERROR]${NC} Please run as root: sudo $0"
    exit 1
fi

echo ""
echo "This will uninstall Matomo Receiver and remove:"
echo "  - systemd service"
echo "  - logrotate config"
echo "  - journald config"
echo ""
echo "Data directory $INSTALL_DIR will be PRESERVED."
echo ""
read -p "Continue? [y/N] " -n 1 -r
echo ""
if [[ ! $REPLY =~ ^[Yy]$ ]]; then
    exit 0
fi

log_info "Stopping service..."
systemctl stop matomo-receiver.service 2>/dev/null || true

log_info "Disabling auto-start..."
systemctl disable matomo-receiver.service 2>/dev/null || true

log_info "Removing systemd service..."
rm -f /etc/systemd/system/matomo-receiver.service
systemctl daemon-reload

log_info "Removing logrotate config..."
rm -f /etc/logrotate.d/matomo-receiver

log_info "Removing journald config..."
rm -f /etc/systemd/journald.conf.d/matomo-receiver.conf

log_warn "Data directory preserved: $INSTALL_DIR"
log_warn "To remove completely: sudo rm -rf $INSTALL_DIR"
log_warn "To remove user: sudo userdel $SERVICE_USER"

echo ""
log_info "Uninstallation complete!"
