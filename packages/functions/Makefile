.PHONY: build build-api build-indexer build-consistency-manager build-user-onboarding build-user-approval package package-api package-indexer package-user-onboarding package-user-approval clean lint format run-api-local emulator-up emulator-down test-integration
# Build settings for AWS Lambda (ARM64)
GOOS := linux
GOARCH := arm64
LDFLAGS := -s -w

# Output directory
BIN_DIR := bin

# Package directory
PACKAGE_DIR := dist

# Build API handler for Lambda
build-api:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o api/$(BIN_DIR)/bootstrap ./api/cmd

# Build Indexer for Lambda
build-indexer:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o index-items/$(BIN_DIR)/bootstrap ./index-items/cmd

build-consistency-manager:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o consistency-manager/$(BIN_DIR)/bootstrap ./consistency-manager/cmd

build-user-onboarding:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o user-onboarding/$(BIN_DIR)/bootstrap ./user-onboarding/cmd

build-user-approval:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o user-approval/$(BIN_DIR)/bootstrap ./user-approval/cmd

# Build all Lambda binaries
build: build-api build-indexer build-consistency-manager build-user-onboarding build-user-approval

package-api: build-api
	mkdir -p api/$(PACKAGE_DIR)
	cd api/$(BIN_DIR) && zip ../$(PACKAGE_DIR)/api.zip bootstrap

package-indexer: build-indexer
	mkdir -p index-items/$(PACKAGE_DIR)
	cd index-items/$(BIN_DIR) && zip ../$(PACKAGE_DIR)/indexer.zip bootstrap

package-consistency-manager: build-consistency-manager
	mkdir -p consistency-manager/$(PACKAGE_DIR)
	cd consistency-manager/$(BIN_DIR) && zip ../$(PACKAGE_DIR)/consistency-mgr.zip bootstrap

package-user-onboarding: build-user-onboarding
	mkdir -p user-onboarding/$(PACKAGE_DIR)
	cd user-onboarding/$(BIN_DIR) && zip ../$(PACKAGE_DIR)/user-onboarding.zip bootstrap

package-user-approval: build-user-approval
	mkdir -p user-approval/$(PACKAGE_DIR)
	cd user-approval/$(BIN_DIR) && zip ../$(PACKAGE_DIR)/user-approval.zip bootstrap

# Package all Lambdas
package: package-api package-indexer package-consistency-manager package-user-onboarding package-user-approval

# Lint all Go code, integration tests included (they are behind a build tag)
lint:
	golangci-lint run --build-tags integration ./...

# Format all Go code. Formatters read source text, so build tags are irrelevant here
# (and `golangci-lint fmt` has no --build-tags flag).
format:
	golangci-lint fmt ./...

# Integration tests run against a local AWS Emulator container instead of real AWS, so
# they need no AWS account and can never touch the production table. Each
# `test-integration` run starts a fresh emulator (state is in memory only) and stops it
# afterwards, whatever the result.

# The image is shared by all projects and built from the platform repository
# (github.com/Maev4l/platform, `aws-emulator/`): `make -C <platform>/aws-emulator update`.
# Override PLATFORM_DIR when the platform repository is not cloned next to this one.
EMULATOR_IMAGE  ?= aws-emulator
PLATFORM_DIR    ?= $(abspath $(CURDIR)/../../../platform)
# 9297 belongs to meal-planner: both projects can run their emulator side by side.
EMULATOR_PORT   ?= 9298
EMULATOR_NAME   := alexandria-aws-emulator-$(EMULATOR_PORT)
# The emulator writes its per-run config, credentials and CA certificate under
# $HOME/.aws/emulator/<port>/ in the container. We mount the PARENT folder, never the
# port folder itself: the emulator restricts the port folder to mode 700 at start, and
# on Docker Desktop a host-created mount point shows up owned by root inside the
# container, so that chmod fails with "Operation not permitted". Project-local (and
# gitignored) because Docker Desktop refuses to share folders under /private/tmp.
EMULATOR_HOME   := $(CURDIR)/.aws-emulator
EMULATOR_DIR    := $(EMULATOR_HOME)/$(EMULATOR_PORT)
# Same Region as the deployed stack: ARNs and client config look like the real thing.
EMULATOR_REGION := eu-central-1
# Reported in every skip message so a gap is traceable to the emulator build. Evaluated
# lazily: the image is only guaranteed present once emulator-up has run.
EMULATOR_VERSION = $(shell docker run --rm $(EMULATOR_IMAGE) -v 2>/dev/null | sed -n 's/^Version: *//p' | head -1)

# Environment for any process that must talk to the emulator. Real credentials are
# stripped first: environment credentials win over the credentials file, so leaving
# them set would sign requests with real keys (and AWS_ACCOUNT_ID would leak the real
# account into SDK endpoint resolution). The application variables are the names the
# Lambdas read, with test values; later suites rely on them verbatim.
EMULATOR_ENV = env \
	-u AWS_ACCESS_KEY_ID -u AWS_SECRET_ACCESS_KEY -u AWS_SESSION_TOKEN \
	-u AWS_PROFILE -u AWS_DEFAULT_PROFILE -u AWS_ACCOUNT_ID \
	-u AWS_WEB_IDENTITY_TOKEN_FILE -u AWS_ROLE_ARN -u AWS_ROLE_SESSION_NAME \
	-u AWS_CONTAINER_CREDENTIALS_RELATIVE_URI -u AWS_CONTAINER_CREDENTIALS_FULL_URI \
	-u AWS_CONTAINER_AUTHORIZATION_TOKEN \
	AWS_ENDPOINT_URL=https://127.0.0.1:$(EMULATOR_PORT) \
	AWS_SHARED_CREDENTIALS_FILE=$(EMULATOR_DIR)/emulator_credentials \
	AWS_CONFIG_FILE=$(EMULATOR_DIR)/config \
	AWS_CA_BUNDLE=$(EMULATOR_DIR)/ca.pem \
	AWS_EC2_METADATA_DISABLED=true \
	AWS_REGION=$(EMULATOR_REGION) AWS_DEFAULT_REGION=$(EMULATOR_REGION) \
	REGION=$(EMULATOR_REGION) \
	DYNAMODB_TABLE_NAME=alexandria \
	S3_PICTURES_BUCKET=alexandria-test \
	S3_INDEX_BUCKET=alexandria-test \
	GLOBAL_INDEX_FILE_NAME=global-index.tar.gz \
	SHARE_LIBRARIES_FILE_NAME=shared-libraries.json \
	LEK_SECRET_KEY=alexandria.lastevaluatedkey.secret \
	EMULATOR_VERSION="$(EMULATOR_VERSION)"

# Start the emulator in the background and wait until it is healthy.
#  - a missing image is built from the platform repository (never rebuilt here, so the
#    build and its cleanup logic live in one place for every project)
#  - published on 127.0.0.1 only: never reachable from the network
#  - telemetry off: this is a test harness, nothing should phone home
#  - idle timeout: a forgotten emulator does not linger forever
#  - no --rm: if the emulator dies at start, its logs must still be readable below
emulator-up:
	@docker image inspect $(EMULATOR_IMAGE) >/dev/null 2>&1 || { \
		[ -f "$(PLATFORM_DIR)/aws-emulator/Makefile" ] || { \
			echo "Image '$(EMULATOR_IMAGE)' not found, and no platform repository at $(PLATFORM_DIR)."; \
			echo "Clone github.com/Maev4l/platform there (or pass PLATFORM_DIR=...), then run: make -C ../platform/aws-emulator update"; exit 1; }; \
		$(MAKE) --no-print-directory -C "$(PLATFORM_DIR)/aws-emulator" build; }
	@mkdir -p $(EMULATOR_HOME)
	@docker rm -f $(EMULATOR_NAME) >/dev/null 2>&1 || true
	@docker run -d --name $(EMULATOR_NAME) \
		--cap-drop ALL --security-opt no-new-privileges --read-only \
		-e EMULATOR_TELEMETRY=off \
		-p 127.0.0.1:$(EMULATOR_PORT):$(EMULATOR_PORT) \
		-v "$(EMULATOR_HOME):/home/emulator/.aws/emulator" \
		$(EMULATOR_IMAGE) -p $(EMULATOR_PORT) --idle-timeout 1800 >/dev/null
	@for i in $$(seq 30); do \
		curl -sf --cacert $(EMULATOR_DIR)/ca.pem https://127.0.0.1:$(EMULATOR_PORT)/__admin/health >/dev/null 2>&1 \
			&& echo "AWS Emulator ready on 127.0.0.1:$(EMULATOR_PORT)" && exit 0; \
		sleep 1; \
	done; \
	echo "AWS Emulator did not become healthy:"; docker logs $(EMULATOR_NAME) 2>&1 | tail -20; \
	docker rm -f $(EMULATOR_NAME) >/dev/null 2>&1; exit 1

# Stop the emulator (SIGTERM: it deletes its per-run files and drops all state), then
# remove the container.
emulator-down:
	@docker stop $(EMULATOR_NAME) >/dev/null 2>&1 || true
	@docker rm $(EMULATOR_NAME) >/dev/null 2>&1 || true

# Run unit + integration tests (build tag `integration`) against a fresh emulator. The
# test status is preserved: the emulator is torn down first, then make exits with it.
test-integration: emulator-up
	@$(EMULATOR_ENV) go test -tags integration -count=1 ./... ; \
	status=$$?; $(MAKE) --no-print-directory emulator-down; exit $$status


# Run the API lambda locally as a plain HTTP server (Web Adapter mode).
# Requires AWS credentials in the environment (e.g. `aws sso login`)
# and env vars sourced from api/.env.local (copy from .env.local.example).
run-api-local:
	@test -f api/.env.local || (echo "Missing api/.env.local — copy from api/.env.local.example"; exit 1)
	@set -a && . ./api/.env.local && set +a && go run ./api/cmd

clean:
	rm -rf api/$(BIN_DIR)
	rm -rf api/$(PACKAGE_DIR)
	rm -rf index-items/$(BIN_DIR)
	rm -rf index-items/$(PACKAGE_DIR)
	rm -rf consistency-manager/$(BIN_DIR)
	rm -rf consistency-manager/$(PACKAGE_DIR)
	rm -rf user-onboarding/$(BIN_DIR)
	rm -rf user-onboarding/$(PACKAGE_DIR)
	rm -rf user-approval/$(BIN_DIR)
	rm -rf user-approval/$(PACKAGE_DIR)
	rm -rf .serverless