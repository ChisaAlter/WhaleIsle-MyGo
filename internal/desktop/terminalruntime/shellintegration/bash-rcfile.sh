# WhaleIsle-generated interactive bash startup file.
# shellcheck shell=bash
[[ -f /etc/bash.bashrc ]] && source /etc/bash.bashrc
[[ -f ~/.bashrc ]] && source ~/.bashrc
source "$(dirname "${BASH_SOURCE[0]}")/bash-integration.sh"
