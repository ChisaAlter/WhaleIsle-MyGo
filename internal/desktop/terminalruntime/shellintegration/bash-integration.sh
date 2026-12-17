# WhaleIsle shell integration. Emits the OSC 133 semantic prompt sequences.
# shellcheck shell=bash

__whaleisle_precmd() {
  local __whaleisle_status=$?
  if [[ ${__whaleisle_prompt_seen:-0} == 1 ]]; then
    printf '\033]133;D;%s\007' "$__whaleisle_status"
  fi
  printf '\033]133;A\007\033]133;B\007'
  __whaleisle_prompt_seen=1
  return "$__whaleisle_status"
}

__whaleisle_preexec() {
  [[ -n ${COMP_LINE:-} ]] && return
  printf '\033]133;C\007'
}

if [[ -n ${PROMPT_COMMAND:-} ]]; then
  PROMPT_COMMAND="__whaleisle_precmd;${PROMPT_COMMAND}"
else
  PROMPT_COMMAND="__whaleisle_precmd"
fi
if [[ -z $(trap -p DEBUG) ]]; then
  trap '__whaleisle_preexec' DEBUG
fi
