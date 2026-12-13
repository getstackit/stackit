#!/usr/bin/env bash
set -euo pipefail

tier="${1:-all}"

integration_packages='/internal/(integration|cli/integrations|actions/integrations|api/store)($|/)'
git_actions='absorb|checkout|create|delete|describe|doctor|flatten|fold|foreach|freeze|get|hooks|lock|merge|modify|move|navigation|pluck|pop|restack|scope|split|squash|stacklog|submit|sync|track|undo|untrack|validation|worktree'
git_scenario_packages="/internal/actions(/(${git_actions}))?$"
git_scenario_packages+='|/internal/cli(/(branch|navigation|stack(/merge)?))?$'
git_scenario_packages+='|/internal/(api/handlers|api/provision|engine|git|pr|shippable|tui|worktree)$'
git_scenario_packages+='|/testhelpers(/(inprocess|scenario))?$'

list_all_packages() {
  go list ./... | grep -v '/node_modules/'
}

case "$tier" in
  all)
    list_all_packages
    ;;

  race)
    go list ./internal/workpool ./internal/git ./internal/engine ./internal/pr \
      ./internal/actions/{restack,submit,sync}
    ;;

  fast)
    list_all_packages | grep -Ev "${integration_packages}|${git_scenario_packages}"
    ;;

  git)
    list_all_packages | grep -Ev "$integration_packages" | grep -E "$git_scenario_packages"
    ;;

  integration)
    list_all_packages | grep -E "$integration_packages"
    ;;

  unit)
    list_all_packages | grep -Ev "${integration_packages}|${git_scenario_packages}|/internal/config$|/internal/github$|/internal/rerere$"
    ;;

  *)
    echo "usage: $0 [all|fast|git|integration|unit|race]" >&2
    exit 2
    ;;
esac
