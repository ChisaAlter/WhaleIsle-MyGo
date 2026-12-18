# WhaleIsle-generated login bash startup file, loaded through ENV in POSIX
# mode because login shells ignore --rcfile. POSIX mode ends before the
# ordinary login files run.
unset ENV
set +o posix 2>/dev/null || true
[[ -f /etc/profile ]] && source /etc/profile
if [[ -f ~/.bash_profile ]]; then
  source ~/.bash_profile
elif [[ -f ~/.bash_login ]]; then
  source ~/.bash_login
elif [[ -f ~/.profile ]]; then
  source ~/.profile
fi
source "$(dirname "${BASH_SOURCE[0]}")/bash-integration.sh"
