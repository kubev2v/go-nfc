# Public interface for the nbdkit-nfc plugin image.
#
#   make build
#   make test [PLUGIN_IMAGE=repo:tag]
#   make push [PLUGIN_IMAGE=repo:tag]
#   make release                 # build, test, push
#   make vendor                  # re-vendor nbdkit bindings + headers

CONFIG ?= build-config.yaml
PLUGIN_IMAGE ?=

.PHONY: help build test push release vendor

help:
	@printf '%s\n' \
	  'make build                          build the plugin image from this repository' \
	  'make test [PLUGIN_IMAGE=repo:tag]   dump-plugin using the test Containerfile' \
	  'make push [PLUGIN_IMAGE=repo:tag]   tag {prefix}-b and push the plugin image' \
	  'make release                        build, test, then push' \
	  'make vendor                         re-vendor nbdkit bindings + headers (scripts/vendor-nbdkit.sh)' \
	  '' \
	  'CONFIG=$(CONFIG)  (override with make CONFIG=path.yaml ...)' \
	  'PLUGIN_IMAGE defaults to the image from the last make build'

build:
	bash scripts/build.sh --config "$(CONFIG)"

vendor:
	bash scripts/vendor-nbdkit.sh

test:
	bash scripts/test.sh --config "$(CONFIG)" $(if $(PLUGIN_IMAGE),--plugin-image "$(PLUGIN_IMAGE)",)

push:
	bash scripts/push.sh --config "$(CONFIG)" $(if $(PLUGIN_IMAGE),--plugin-image "$(PLUGIN_IMAGE)",)

release:
	$(MAKE) build CONFIG="$(CONFIG)"
	$(MAKE) test CONFIG="$(CONFIG)" $(if $(PLUGIN_IMAGE),PLUGIN_IMAGE="$(PLUGIN_IMAGE)",)
	$(MAKE) push CONFIG="$(CONFIG)" $(if $(PLUGIN_IMAGE),PLUGIN_IMAGE="$(PLUGIN_IMAGE)",)
