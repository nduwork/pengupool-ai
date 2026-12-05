# store-dir.sh: the store directory, decided as store.DefaultDir does (internal/store/store.go).
# internal/node/install.go carries the function below verbatim (a test checks), for a node's shell.
# store_dir: prints $PENGUPOOL_HOME/v2 when PENGUPOOL_HOME is set; else ~/.pengupool-ai when a store is
# there; else ~/.pengupool-ai/v2 when a store is there; else ~/.pengupool-ai. A store: any of state.json,
# state.json.bak or config.json.
store_dir() { _sd_b="$HOME/.pengupool-ai"; _sd_s() { [ -f "$1/state.json" ] || [ -f "$1/state.json.bak" ] || [ -f "$1/config.json" ]; }; if [ -n "${PENGUPOOL_HOME:-}" ]; then printf '%s\n' "${PENGUPOOL_HOME%/}/v2"; elif ! _sd_s "$_sd_b" && _sd_s "$_sd_b/v2"; then printf '%s\n' "$_sd_b/v2"; else printf '%s\n' "$_sd_b"; fi; }
