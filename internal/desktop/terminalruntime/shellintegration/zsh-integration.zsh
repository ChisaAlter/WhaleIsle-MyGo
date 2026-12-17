# WhaleIsle shell integration. Emits the OSC 133 semantic prompt sequences.
autoload -Uz add-zsh-hook 2>/dev/null || return 0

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
  printf '\033]133;C\007'
}

add-zsh-hook precmd __whaleisle_precmd
add-zsh-hook preexec __whaleisle_preexec
