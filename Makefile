.PHONY: setconfig test run mission-test build build-noextra build-debug debug install install-data uninstall lint lintall install-linters installdelve checkdelve fetch-onnx install-onnx-deps start-asr stop-asr start-tts stop-tts audio-start audio-stop audio-restart audio-status tts-models tts-loaded tts-unload

# --- Local audio backends (ASR + TTS) -------------------------------------- #
# crispasr serves an OpenAI-compatible /v1/audio/transcriptions (gf-lt STT_URL).
CrispASRDir     ?= /mnt/nvme/llms/CrispASR
CrispASRBin     ?= $(CrispASRDir)/build/bin/crispasr
CrispASRBackend ?= parakeet
CrispASRModel   ?= $(CrispASRDir)/models/parakeet-primeline-q8_0.gguf
ASRHost         ?= 127.0.0.1
ASRPort         ?= 8085

# audio.cpp server serves /v1/audio/speech (gf-lt TTS_URL). TTSPort must match
# the "port" in AudioCppConfig.
AudioCppServer ?= /mnt/nvme/projects_heavy/ttss/audio.cpp/build/linux-cuda-release/bin/audiocpp_server
AudioCppSpecs  ?= /mnt/nvme/projects_heavy/ttss/audio.cpp/model_specs
AudioCppConfig ?= server.json
TTSPort        ?= 8081

# Background servers keep their pid + log here (gitignored).
RunDir ?= .run

run: setconfig
	go build -tags extra -o gf-lt && ./gf-lt -config $(CURDIR)/config.toml

mission-test: setconfig
	@set -e; \
	ID=$$(date +%s); \
	REPO=/tmp/gf-lt-test-repo-$$ID; \
	ISSUES=/tmp/gf-lt-test-issues-$$ID; \
	SRC=$$(pwd); \
	echo "=== Setting up test environment ==="; \
	mkdir -p $$REPO $$ISSUES/open; \
	cp -r cli-tests/test-mission-repo/* $$REPO/; \
	(cd $$REPO && git -c init.defaultBranch=main init && git add . && git commit -m "initial" >/dev/null 2>&1); \
	cp $$SRC/issues/open/1.json $$ISSUES/open/1.json; \
	python3 -c "import json; i=json.load(open('$$ISSUES/open/1.json')); i['project_path']='$$REPO'; json.dump(i, open('$$ISSUES/open/1.json','w'))"; \
	go build -tags extra -o gf-lt && \
	GF_LT_MODEL="unsloth-gemma-4-31b-novision" \
	./gf-lt -config $(CURDIR)/config.toml --mission --issue-id 1 \
		--pm-interval 20 \
		--api http://localhost:8080/v1/chat/completions \
		--issues-dir $$ISSUES; \
	rc=$$?; \
	echo "=== Test artifacts in $$REPO ==="; \
	exit $$rc

build:
	go build -tags extra -o gf-lt

test: setconfig
	GF_LT_CONFIG=$(CURDIR)/config.toml go test ./...

build-noextra:
	go build -tags '!extra' -o gf-lt

build-debug:
	go build -gcflags="all=-N -l" -tags extra -o gf-lt

debug: build-debug
	dlv exec --headless --accept-multiclient --listen=:2345 ./gf-lt -- -config $(CURDIR)/config.toml

BINDIR ?= $(HOME)/.local/bin
CONFIGDIR ?= $(HOME)/.config/gf-lt

install: build install-data
	install -d $(DESTDIR)$(BINDIR)
	install -m 755 gf-lt $(DESTDIR)$(BINDIR)/gf-lt
	@echo "Installed gf-lt to $(DESTDIR)$(BINDIR)/gf-lt"
	@echo "Make sure $(DESTDIR)$(BINDIR) is in your PATH"

# Note: the audio.cpp TTS config (server.json) is intentionally NOT installed:
# gf-lt never reads it, it holds machine-specific model paths, and `make
# start-tts` launches the server from the source checkout with ./server.json.
# Only the template ships, as a reference.
install-data:
	install -d $(CONFIGDIR)/sysprompts
	@if [ -f $(CONFIGDIR)/config.toml ]; then \
		echo "Keeping existing $(CONFIGDIR)/config.toml"; \
	else \
		install -m 644 config.example.toml $(CONFIGDIR)/config.toml; \
	fi
	cp sysprompts/*.json $(CONFIGDIR)/sysprompts/ 2>/dev/null || true
	cp sysprompts/*.png $(CONFIGDIR)/sysprompts/ 2>/dev/null || true
	install -m 644 server.example.json $(CONFIGDIR)/server.example.json
	@echo ""
	@echo "Config installed to: $(CONFIGDIR)/config.toml"
	@echo "Edit it to set your API keys and model."
	@echo "TTS server template (reference only): $(CONFIGDIR)/server.example.json"
	@echo ""

uninstall:
	@echo "Removing gf-lt binary..."
	rm -f $(DESTDIR)$(BINDIR)/gf-lt
	@echo "Remove $(CONFIGDIR) and its contents? [y/N]"; \
	read -r ans; \
	if [ "$$ans" = "y" ] || [ "$$ans" = "Y" ]; then \
		rm -rf $(CONFIGDIR); \
		echo "Removed $(CONFIGDIR)"; \
	else \
		echo "Skipped, leave $(CONFIGDIR) as-is"; \
	fi

noextra-run: setconfig
	go build -tags '!extra' -o gf-lt && ./gf-lt -config $(CURDIR)/config.toml

setconfig:
	find config.toml &>/dev/null || cp config.example.toml config.toml

installdelve:
	go install github.com/go-delve/delve/cmd/dlv@latest

checkdelve:
	which dlv &>/dev/null || installdelve

install-linters: ## Install additional linters (noblanks)
	go install github.com/GrailFinder/noblanks-linter/cmd/noblanks@latest

lint: ## Run linters. Use make install-linters first.
	golangci-lint run -c .golangci.yml ./...

lintall: lint
	noblanks ./...

fetch-onnx:
	mkdir -p onnx/embedgemma && curl -o onnx/embedgemma/config.json -L https://huggingface.co/onnx-community/embeddinggemma-300m-ONNX/resolve/main/config.json && curl -o onnx/embedgemma/tokenizer.json -L https://huggingface.co/onnx-community/embeddinggemma-300m-ONNX/resolve/main/tokenizer.json && curl -o onnx/embedgemma/model_q4.onnx -L https://huggingface.co/onnx-community/embeddinggemma-300m-ONNX/resolve/main/onnx/model_q4.onnx && curl -o onnx/embedgemma/model_q4.onnx_data -L https://huggingface.co/onnx-community/embeddinggemma-300m-ONNX/resolve/main/onnx/model_q4.onnx_data?download=true

install-onnx-deps: ## Install ONNX Runtime with CUDA support (or CPU fallback)
	@echo "=== ONNX Runtime Installer ===" && \
	echo "" && \
	echo "Checking for existing ONNX Runtime..." && \
	if ldconfig -p 2>/dev/null | grep -q libonnxruntime.so.1; then \
		echo "ONNX Runtime is already installed:" && \
		ldconfig -p 2>/dev/null | grep libonnxruntime && \
		echo "" && \
		echo "Skipping installation. To reinstall, remove existing libs first:" && \
		echo "  sudo rm -f /usr/local/lib/libonnxruntime*.so*" && \
		exit 0; \
	fi && \
	echo "No ONNX Runtime found. Proceeding with installation..." && \
	echo "" && \
	echo "Detecting CUDA version..." && \
	HAS_CUDA=0 && \
	if command -v nvidia-smi >/dev/null 2>&1; then \
		CUDA_INFO=$$(nvidia-smi --query-gpu=driver_version --format=csv,noheader 2>/dev/null | head -1) && \
		if [ -n "$$CUDA_INFO" ]; then \
			echo "Found NVIDIA GPU with driver: $$CUDA_INFO" && \
			HAS_CUDA=1; \
		else \
			echo "NVIDIA driver found but could not detect CUDA version"; \
		fi; \
	else \
		echo "No NVIDIA GPU detected (nvidia-smi not found)"; \
	fi && \
	echo "" && \
	echo "Determining ONNX Runtime version..." && \
	ARCH=$$(uname -m) && \
	if [ "$$ARCH" = "x86_64" ]; then \
		ONNX_ARCH="x64"; \
	elif [ "$$ARCH" = "aarch64" ] || [ "$$ARCH" = "arm64" ]; then \
		ONNX_ARCH="aarch64"; \
	else \
		echo "Unsupported architecture: $$ARCH" && \
		exit 1; \
	fi && \
	echo "Detected architecture: $$ARCH (ONNX runtime: $$ONNX_ARCH)" && \
	if [ "$$HAS_CUDA" = "1" ]; then \
		echo "Installing ONNX Runtime with CUDA support..."; \
		ONNX_VERSION="1.24.2"; \
	else \
		echo "Installing ONNX Runtime (CPU version)..."; \
		ONNX_VERSION="1.24.2"; \
	fi && \
	FILENAME="onnxruntime-linux-$${ONNX_ARCH}-${ONNX_VERSION}.tgz" && \
	URL="https://github.com/microsoft/onnxruntime/releases/download/v$${ONNX_VERSION}/$${FILENAME}" && \
	echo "Downloading $${URL}..." && \
	mkdir -p /tmp/onnx-install && \
	curl -L -o /tmp/onnx-install/$${FILENAME} "$${URL}" || { \
		echo "Failed to download ONNX Runtime v$${ONNX_VERSION}. Trying v1.18.0..." && \
		ONNX_VERSION="1.18.0" && \
		FILENAME="onnxruntime-linux-$${ONNX_ARCH}-${ONNX_VERSION}.tgz" && \
		URL="https://github.com/microsoft/onnxruntime/releases/download/v$${ONNX_VERSION}/$${FILENAME}" && \
		curl -L -o /tmp/onnx-install/$${FILENAME} "$${URL}" || { \
			echo "ERROR: Failed to download ONNX Runtime from GitHub" && \
			echo "" && \
			echo "Please install manually:" && \
			echo "  1. Go to https://github.com/microsoft/onnxruntime/releases" && \
			echo "  2. Download onnxruntime-linux-$${ONNX_ARCH}-VERSION.tgz" && \
			echo "  3. Extract and copy to /usr/local/lib:" && \
			echo "     tar -xzf onnxruntime-linux-$${ONNX_ARCH}-VERSION.tgz" && \
			echo "     sudo cp -r onnxruntime-linux-$${ONNX_ARCH}-VERSION/lib/* /usr/local/lib/" && \
			echo "     sudo ldconfig" && \
			exit 1; \
		}; \
	} && \
	echo "Extracting..." && \
	cd /tmp/onnx-install && tar -xzf $${FILENAME} && \
	echo "Installing to /usr/local/lib..." && \
	ONNX_DIR=$$(find /tmp/onnx-install -maxdepth 1 -type d -name "onnxruntime-linux-*") && \
	if [ -d "$${ONNX_DIR}/lib" ]; then \
		cp -r $${ONNX_DIR}/lib/* /usr/local/lib/ 2>/dev/null || sudo cp -r $${ONNX_DIR}/lib/* /usr/local/lib/; \
	else \
		echo "ERROR: Could not find lib directory in extracted archive" && \
		exit 1; \
	fi && \
	echo "Updating library cache..." && \
	sudo ldconfig 2>/dev/null || ldconfig && \
	echo "" && \
	echo "=== Installation complete! ===" && \
	echo "" && \
	echo "Installed libraries:" && \
	ldconfig -p | grep libonnxruntime || echo "(libraries may require logout/relogin to appear)" && \
	echo "" && \
	if [ "$$HAS_CUDA" = "1" ]; then \
		echo "NOTE: CUDA-enabled ONNX Runtime installed."; \
		echo "Ensure you also have CUDA libraries installed:"; \
		echo "  - libcudnn, libcublas, libcurand"; \
	else \
		echo "NOTE: CPU-only ONNX Runtime installed."; \
		echo "For GPU support, install CUDA and re-run this script."; \
	fi && \
	rm -rf /tmp/onnx-install

# --- Audio server lifecycle ------------------------------------------------ #

start-asr: ## Start the CrispASR OpenAI-compatible server
	@mkdir -p $(RunDir)
	@if [ -f $(RunDir)/asr.pid ] && kill -0 $$(cat $(RunDir)/asr.pid) 2>/dev/null; then \
		echo "asr: already running (pid $$(cat $(RunDir)/asr.pid))"; \
	elif lsof -ti tcp:$(ASRPort) >/dev/null 2>&1; then \
		echo "asr: port $(ASRPort) already in use (pid $$(lsof -ti tcp:$(ASRPort) | tr '\n' ' '))"; \
	else \
		nohup $(CrispASRBin) --server --backend $(CrispASRBackend) \
			-m $(CrispASRModel) --host $(ASRHost) --port $(ASRPort) \
			>$(RunDir)/asr.log 2>&1 & \
		echo $$! > $(RunDir)/asr.pid; \
		echo "asr: started (pid $$(cat $(RunDir)/asr.pid)) on $(ASRHost):$(ASRPort), log $(RunDir)/asr.log"; \
	fi

stop-asr: ## Stop the CrispASR server
	@stopped=0; \
	if [ -f $(RunDir)/asr.pid ] && kill -0 $$(cat $(RunDir)/asr.pid) 2>/dev/null; then \
		pid=$$(cat $(RunDir)/asr.pid); kill $$pid 2>/dev/null; stopped=1; \
		sleep 1; kill -0 $$pid 2>/dev/null && kill -9 $$pid 2>/dev/null; \
		echo "asr: stopped pid $$pid"; \
	fi; \
	pids=$$(lsof -ti tcp:$(ASRPort) 2>/dev/null); \
	if [ -n "$$pids" ]; then \
		echo "$$pids" | xargs -r kill; \
		echo "asr: stopped listener(s) on port $(ASRPort): $$(echo $$pids | tr '\n' ' ')"; stopped=1; \
	fi; \
	[ "$$stopped" = 1 ] || echo "asr: not running"; \
	rm -f $(RunDir)/asr.pid

start-tts: ## Start the audio.cpp TTS server
	@if [ ! -f $(AudioCppConfig) ]; then \
		echo "tts: $(AudioCppConfig) missing, copying server.example.json"; \
		cp server.example.json $(AudioCppConfig); \
	fi
	@mkdir -p $(RunDir)
	@if [ -f $(RunDir)/tts.pid ] && kill -0 $$(cat $(RunDir)/tts.pid) 2>/dev/null; then \
		echo "tts: already running (pid $$(cat $(RunDir)/tts.pid))"; \
	elif lsof -ti tcp:$(TTSPort) >/dev/null 2>&1; then \
		echo "tts: port $(TTSPort) already in use (pid $$(lsof -ti tcp:$(TTSPort) | tr '\n' ' '))"; \
	else \
		nohup $(AudioCppServer) --config $(AudioCppConfig) --log \
			--model-spec-override $(AudioCppSpecs) \
			>$(RunDir)/tts.log 2>&1 & \
		echo $$! > $(RunDir)/tts.pid; \
		echo "tts: started (pid $$(cat $(RunDir)/tts.pid)) on port $(TTSPort), log $(RunDir)/tts.log"; \
	fi

stop-tts: ## Stop the audio.cpp TTS server
	@stopped=0; \
	if [ -f $(RunDir)/tts.pid ] && kill -0 $$(cat $(RunDir)/tts.pid) 2>/dev/null; then \
		pid=$$(cat $(RunDir)/tts.pid); kill $$pid 2>/dev/null; stopped=1; \
		sleep 1; kill -0 $$pid 2>/dev/null && kill -9 $$pid 2>/dev/null; \
		echo "tts: stopped pid $$pid"; \
	fi; \
	pids=$$(lsof -ti tcp:$(TTSPort) 2>/dev/null); \
	if [ -n "$$pids" ]; then \
		echo "$$pids" | xargs -r kill; \
		echo "tts: stopped listener(s) on port $(TTSPort): $$(echo $$pids | tr '\n' ' ')"; stopped=1; \
	fi; \
	[ "$$stopped" = 1 ] || echo "tts: not running"; \
	rm -f $(RunDir)/tts.pid

audio-start: start-asr start-tts ## Start both audio servers

audio-stop: stop-asr stop-tts ## Stop both audio servers

audio-restart: stop-asr stop-tts start-asr start-tts ## Restart both audio servers (e.g. after editing server.json)

tts-loaded: ## Show which audio.cpp models are resident in VRAM
	@curl -s --max-time 5 http://127.0.0.1:$(TTSPort)/v1/models \
		| python3 -c "import json,sys; [print('  %-16s %s' % (m['id'], 'loaded' if m['loaded'] else '-')) for m in json.load(sys.stdin)['data']]"

tts-unload: ## Unload models from memory (all, or MODEL=<id>); they reload lazily
	@if [ -n "$(MODEL)" ]; then \
		curl -s --max-time 60 -X POST http://127.0.0.1:$(TTSPort)/v1/tasks/unload_models \
			-H 'Content-Type: application/json' -d '{"model_ids":["$(MODEL)"]}'; \
	else \
		curl -s --max-time 60 -X POST http://127.0.0.1:$(TTSPort)/v1/tasks/unload_all_models; \
	fi; echo

audio-status: ## Show what is listening on the ASR/TTS ports
	@for p in $(ASRPort) $(TTSPort); do \
		pid=$$(lsof -ti tcp:$$p 2>/dev/null | tr '\n' ' '); \
		if [ -n "$$pid" ]; then echo "port $$p: pid $$pid"; else echo "port $$p: free"; fi; \
	done

tts-models: ## List the models the audio.cpp TTS server is serving
	@out=$$(curl -s --max-time 5 http://127.0.0.1:$(TTSPort)/v1/models); \
	if [ -z "$$out" ]; then \
		echo "tts: server not reachable on port $(TTSPort)"; \
	else \
		echo "$$out" | python3 -m json.tool 2>/dev/null || echo "$$out"; \
	fi
