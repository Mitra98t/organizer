# Organizer: quick commands. `make` alone shows the list.
# Destructive commands ask for confirmation; to skip it: CONFIRM=1 (e.g. `make demo CONFIRM=1`).

COMPOSE     ?= docker compose
# Where the data is: a folder of this computer (ORGANIZER_DATA=/path in .env, outside Docker) or the Docker volume.
DATA_PATH   := $(shell sed -n 's/^ORGANIZER_DATA=//p' .env 2>/dev/null | tail -n 1)
DATA_VOLUME := $(or $(DATA_PATH),organizer_organizer-data)
# Where the backups go: ORGANIZER_BACKUPS=/path in .env (e.g. a folder next to the data), otherwise backups/ here.
BACKUPS     := $(or $(shell sed -n 's/^ORGANIZER_BACKUPS=//p' .env 2>/dev/null | tail -n 1),backups)
APP_PORT    ?= 8080
# The project's version (the VERSION file), stamped in the binary: the server reads VERSION next to the app first and
# this when it is not there (go/internal/tokens).
VERSION     := $(shell cat VERSION)
GO_LDFLAGS  := -X organizer/internal/tokens.BuildVersion=$(VERSION)
# The server built for this computer (make dev, dev-demo).
GO_SERVER   ?= go/bin/organizer
# PREBUILT=1: the image takes a Linux binary compiled here (make prebuilt) instead of compiling it in Docker
# (Dockerfile, BIN_FROM), for a Docker whose disk has no room for the Go toolchain.
BUILD_ENV    = $(if $(PREBUILT),GO_BIN_FROM=prebuilt)
# The architecture of Docker's machine (arm64 on a Mac with Apple silicon and on the Pi, amd64 on most others), asked
# only when PREBUILT needs it.
DOCKER_ARCH  = $(shell docker version -f '{{.Server.Arch}}' 2>/dev/null)

.DEFAULT_GOAL := help
.PHONY: help up up-go down restart logs ps https wait check-data prebuilt reset protect unprotect access requests demo seed backup backup-auto backup-schedule backup-unschedule backup-log restore \
        users invite workspaces reset-password make-admin mail-helper mail-helper-uninstall feedback tunnel tunnel-off tunnel-status shell info test dev dev-reset dev-demo confirm \
        go-build go-bin go-test

help: ## Shows this list
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# ---------- Docker ----------
up: check-data prebuilt ## Builds and starts the app (http://localhost:8080) [PREBUILT=1: the binary compiled here, needs Go]
	$(BUILD_ENV) $(COMPOSE) up -d --build app
	@$(MAKE) --no-print-directory wait
	@echo "Organizer ready at http://localhost:$(APP_PORT)"

# The name `make up` had while the Go server ran beside the Node one (0.36's first days).
up-go: up

# With PREBUILT=1, the Linux binary for Docker's machine first (the image copies go/bin/organizer-linux-ARCH).
prebuilt:
	$(if $(PREBUILT),cd go && CGO_ENABLED=0 GOOS=linux GOARCH=$(DOCKER_ARCH) go build -trimpath -ldflags "$(GO_LDFLAGS)" -o bin/organizer-linux-$(DOCKER_ARCH) ./cmd/organizer)

down: ## Stops all the containers, tunnel included (the data stays)
	$(COMPOSE) --profile https --profile tunnel down

restart: ## Restarts the app
	$(COMPOSE) restart app
	@$(MAKE) --no-print-directory wait

logs: ## Follows the app's logs
	$(COMPOSE) logs -f --tail=100 app

ps: ## Containers' status
	$(COMPOSE) --profile https --profile tunnel ps

https: check-data prebuilt ## Also starts Caddy with HTTPS (SITE_ADDRESS=... for an IP or a domain)
	$(BUILD_ENV) $(COMPOSE) --profile https up -d --build
	@$(MAKE) --no-print-directory wait
	@echo "Organizer ready at https://$${SITE_ADDRESS:-localhost}"

wait:
	@printf 'Waiting for the server'; \
	for i in $$(seq 1 40); do \
	  if $(COMPOSE) exec -T app wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1; then echo ' ok'; exit 0; fi; \
	  printf '.'; sleep 1; \
	done; echo ' timeout'; $(COMPOSE) logs --tail=30 app; exit 1

# With the data in a folder: it must be there (disk connected), otherwise Docker would start with empty data.
check-data:
	@if [ -n "$(DATA_PATH)" ] && [ ! -d "$(DATA_PATH)" ]; then \
	  echo "The data folder $(DATA_PATH) is not there (is the disk connected?): the app does not start."; exit 1; fi

# ---------- data ----------
reset: confirm ## DELETES all the data (database and files) and starts from scratch
	$(COMPOSE) rm -sf app
	@if [ -n "$(DATA_PATH)" ]; then docker run --rm -v "$(DATA_PATH)":/data alpine find /data -mindepth 1 -delete; \
	else docker volume rm $(DATA_VOLUME) || true; fi
	@$(MAKE) --no-print-directory up

protect: ## Locks the data folder, the backups and .env (Finder asks first, rm refuses): see docs/GUIDE.md
	@./scripts/protect.sh on

unprotect: ## Removes the locks put by make protect
	@./scripts/protect.sh off

demo: reset ## Starts from scratch and loads the demo data (login demo / demo1234)
	@$(MAKE) --no-print-directory seed

# seed, feedback and the commands below run inside the container: the server's own subcommands
# (go/cmd/organizer/cli.go).
SERVER_CLI = /app/organizer

seed: ## Loads the demo data without deleting anything (FORCE=1 if there is data already)
	$(COMPOSE) exec -T app $(SERVER_CLI) demo $(if $(FORCE),--force)
	@echo "Reload the page in the browser to see it."

feedback: ## Exports the open feedback to feedback/ (ALL=1 also the resolved ones): text and screenshots
	@rm -rf feedback
	$(COMPOSE) exec -T app $(SERVER_CLI) feedback-export /tmp/feedback-export $(if $(ALL),--all,)
	@$(COMPOSE) cp app:/tmp/feedback-export ./feedback >/dev/null && echo "Open feedback/ (one folder per feedback, feedback.md + images)"

backup: ## Saves database and uploaded files in backups/ or ORGANIZER_BACKUPS (stops the app for a few seconds)
	@mkdir -p "$(BACKUPS)"
	$(COMPOSE) stop app
	@f="$(BACKUPS)/organizer-$$(date +%Y%m%d-%H%M%S).tgz"; \
	docker run --rm -v "$(DATA_VOLUME)":/data:ro alpine tar czf - -C /data . > "$$f" \
	  && { chflags uchg "$$f" 2>/dev/null || true; } \
	  && echo "Backup saved in $$f ($$(du -h "$$f" | cut -f1))"; \
	$(COMPOSE) start app
	@$(MAKE) --no-print-directory wait

backup-auto: ## Backup without stopping the app; keeps the 2 most recent automatic ones (what the schedule runs)
	@./scripts/backup.sh

backup-schedule: ## Automatic backups at 01:00 and 13:00 (macOS launchd; elsewhere it prints the crontab line)
	@./scripts/backup-schedule.sh on

backup-unschedule: ## Turns the automatic backups off (the files already made stay)
	@./scripts/backup-schedule.sh off

backup-log: ## The last lines of the automatic backups' log
	@./scripts/backup-schedule.sh log

restore: confirm ## Restores a backup: make restore FILE=backups/organizer-....tgz (or the ORGANIZER_BACKUPS folder)
	@test -f "$(FILE)" || { echo "Usage: make restore FILE=$(BACKUPS)/organizer-YYYYMMDD-HHMMSS.tgz"; exit 1; }
	$(COMPOSE) stop app
	docker run --rm -i -v "$(DATA_VOLUME)":/data alpine \
	  sh -c 'find /data -mindepth 1 -delete && tar xzf - -C /data && chown -R 1000:1000 /data' < "$(FILE)"
	$(COMPOSE) start app
	@$(MAKE) --no-print-directory wait

# ---------- users ----------
users: ## Lists the users
	$(COMPOSE) exec -T app $(SERVER_CLI) users

invite: ## Invite code (7 days) for a workspace: make invite [WS=2] (default: the first one)
	$(COMPOSE) exec -T app $(SERVER_CLI) invite $(WS)

workspaces: ## Lists the workspaces
	$(COMPOSE) exec -T app $(SERVER_CLI) workspaces

access: ## Access log: logins and attempts (make access [N=200] [FAILED=1] for only the failed ones)
	$(COMPOSE) exec -T app $(SERVER_CLI) access $(or $(N),50) $(if $(FAILED),failed,)

requests: ## API requests with a token or without login (make requests [N=200] [ONLY=anon|token|errors])
	$(COMPOSE) exec -T app $(SERVER_CLI) requests $(or $(N),50) $(ONLY)

reset-password: ## New password for a user: make reset-password NAME=marco
	@test -n "$(NAME)" || { echo "Usage: make reset-password NAME=username"; exit 1; }
	$(COMPOSE) exec -T app $(SERVER_CLI) reset-password $(NAME)

make-admin: ## Makes someone admin of a workspace: make make-admin NAME=marco [WS=2]
	@test -n "$(NAME)" || { echo "Usage: make make-admin NAME=username [WS=id]"; exit 1; }
	$(COMPOSE) exec -T app $(SERVER_CLI) make-admin $(NAME) $(WS)

# ---------- access from outside (Cloudflare Tunnel, no open ports) ----------
tunnel: ## Access from the internet with your domain via Cloudflare Tunnel (token in .env, see docs/DEPLOY.md)
	@grep -qs '^TUNNEL_TOKEN=.' .env || { echo "TUNNEL_TOKEN is missing in the .env file: see docs/DEPLOY.md"; exit 1; }
	$(COMPOSE) --profile tunnel up -d tunnel
	@sleep 4; $(COMPOSE) --profile tunnel logs --tail=8 tunnel

tunnel-off: ## Turns the tunnel off: the app stays reachable only from this computer
	$(COMPOSE) --profile tunnel stop tunnel

tunnel-status: ## The tunnel's status and the last lines of its log
	@$(COMPOSE) --profile tunnel ps tunnel
	@$(COMPOSE) --profile tunnel logs --tail=20 tunnel

# ---------- mail ----------
mail-helper: ## Installs the helper that opens mails in Thunderbird with the attachments (macOS/Linux)
	tools/install-mail-helper.sh

mail-helper-uninstall: ## Removes the Thunderbird helper
	tools/install-mail-helper.sh --uninstall

# ---------- terminal ----------
shell: ## Shell inside the container
	$(COMPOSE) exec app sh

info: ## Addresses the app can be reached at
	@echo "Local:   http://localhost:$(APP_PORT)"
	@if grep -qs '^APP_BIND=0.0.0.0' .env; then \
	  ip=$$(ipconfig getifaddr en0 2>/dev/null || hostname -I 2>/dev/null | cut -d' ' -f1); \
	  [ -n "$$ip" ] && echo "LAN:     http://$$ip:$(APP_PORT)"; \
	else echo "LAN:     closed (this computer only; APP_BIND=0.0.0.0 in .env to open it)"; fi
	@$(COMPOSE) --profile tunnel ps --status running tunnel 2>/dev/null | grep -q tunnel \
	  && echo "Outside: Cloudflare tunnel on (the address is the public hostname chosen on Cloudflare)" \
	  || echo "Outside: tunnel off (make tunnel)"

# ---------- local development (without Docker, data in ./data) ----------
test: go-test ## Runs the tests: the Go server's, the HTTP contract and the browser's JavaScript (go/README.md, Tests)

dev: go-bin ## Builds and starts the server locally (port 8080, data in ./data); after a change: Ctrl-C and make dev again
	DATA_DIR=data PORT=$(APP_PORT) $(GO_SERVER)

dev-reset: confirm ## DELETES the local data in ./data
	rm -rf data

dev-demo: dev-reset go-bin ## Local data from scratch with the demo data (then: make dev)
	DATA_DIR=data $(GO_SERVER) demo

# ---------- the Go server (go/) ----------
go-build: ## Builds the server for this computer and for the Raspberry Pi: go/bin/organizer, go/bin/organizer-linux-arm64
	cd go && go build -trimpath -ldflags "$(GO_LDFLAGS)" -o bin/organizer ./cmd/organizer
	cd go && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(GO_LDFLAGS)" -o bin/organizer-linux-arm64 ./cmd/organizer
	@ls -lh go/bin

# Only this computer's binary (make dev, dev-demo).
go-bin:
	cd go && go build -trimpath -ldflags "$(GO_LDFLAGS)" -o bin/organizer ./cmd/organizer

go-test: ## Runs the server's tests (go vet included)
	cd go && go vet ./... && go test ./...

confirm:
	@if [ "$(CONFIRM)" != "1" ]; then \
	  printf 'This deletes data. Type "yes" to continue: '; read ans; \
	  [ "$$ans" = "yes" ] || { echo "Cancelled."; exit 1; }; \
	fi
