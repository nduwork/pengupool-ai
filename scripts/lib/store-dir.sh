# store-dir.sh: the store directory, decided as store.DefaultDir does (internal/store/store.go).
# internal/node/install.go carries the function below verbatim (a test checks), for a node's shell.
# store_dir: prints $PENGUPOOL_HOME/v2 when PENGUPOOL_HOME is set; else ~/.pengupool-ai/v2 when a store
# is already there (its state.json); else ~/.pengupool-ai.
store_dir() { if [ -n "${PENGUPOOL_HOME:-}" ]; then echo "$PENGUPOOL_HOME/v2"; elif [ -f "$HOME/.pengupool-ai/v2/state.json" ]; then echo "$HOME/.pengupool-ai/v2"; else echo "$HOME/.pengupool-ai"; fi; }
