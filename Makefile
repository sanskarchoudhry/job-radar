APP_DIR := $(CURDIR)
CRON_CMD := /usr/bin/flock -n /tmp/job-radar.lock /bin/bash -c 'cd $(APP_DIR) && DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$$(id -u)/bus ./job-radar -since 2h >> $(APP_DIR)/radar.log 2>&1'
CRON_ENTRY := 0 * * * * $(CRON_CMD)

.PHONY: test build run cron-run cron-install cron-status logs

test:
	go test -race ./...

build:
	go build -o job-radar ./cmd/radar

run: build
	./job-radar -since 24h

cron-run: build
	$(CRON_CMD)
	@tail -n 15 $(APP_DIR)/radar.log

cron-install: build
	@(crontab -l 2>/dev/null | grep -v "job-radar"; echo "$(CRON_ENTRY)") | crontab -
	@echo "Installed hourly cron job:"
	@crontab -l | grep "job-radar"

cron-status:
	@crontab -l 2>/dev/null | grep "job-radar" || echo "No job-radar cron installed"

logs:
	@tail -n 30 -f $(APP_DIR)/radar.log
