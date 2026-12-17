# WhaleIsle shell integration. Emits the OSC 133 semantic prompt sequences.
# shellcheck shell=bash

__whaleisle_preexec() {
  [[ -n ${COMP_LINE:-} ]] && return
  [[ ${__whaleisle_in_prompt:-0} == 1 ]] && return
  case ${BASH_COMMAND:-} in
    __whaleisle_*) return ;;
  esac
  if [[ ${__whaleisle_ready:-0} == 1 ]]; then
    printf '\033]133;C\007'
    __whaleisle_ready=0
    __whaleisle_executed=1
  fi
}

__whaleisle_precmd() {
  local __whaleisle_status=$1
  if [[ ${__whaleisle_executed:-0} == 1 ]]; then
    printf '\033]133;D;%s\007' "$__whaleisle_status"
  fi
  __whaleisle_executed=0
  printf '\033]133;A\007\033]133;B\007'
  return "$__whaleisle_status"
}

__whaleisle_prompt_command() {
  local __whaleisle_status=${__whaleisle_last_status:-0}
  __whaleisle_precmd "$__whaleisle_status"
  if [[ -n ${__whaleisle_user_prompt_command:-} ]]; then
    eval "$__whaleisle_user_prompt_command"
  fi
  return "$__whaleisle_status"
}

__whaleisle_user_prompt_command=${PROMPT_COMMAND-}
PROMPT_COMMAND='__whaleisle_last_status=$?; __whaleisle_in_prompt=1; __whaleisle_prompt_command; __whaleisle_in_prompt=0; __whaleisle_ready=1'
if [[ -z $(trap -p DEBUG) ]]; then
  trap '__whaleisle_preexec' DEBUG
fi
