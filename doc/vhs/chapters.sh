# A short heading above each live command in the README recording.
chapter() {
  clear
  printf '\033[1;38;2;16;28;46;48;2;88;237;200m STACKIT \033[0m  \033[38;2;158;197;255m0%s/03\033[0m  \033[1m%s\033[0m\n\n' "$1" "$2"
}
