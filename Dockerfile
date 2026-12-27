FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum *.go index.html login.html live.js users.js playback.js backup.js watch.html ai.js weekly-schedule.js locale.js dashboard.css ./
COPY home-assistant-addon/maxsi_nvr/ home-assistant-addon/maxsi_nvr/
COPY custom_components/maxsi_nvr/ custom_components/maxsi_nvr/
COPY fonts/inter-v4.1.woff2 fonts/inter-v4.1.woff2
RUN CGO_ENABLED=0 go build -trimpath -o /maxsi-nvr .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg tzdata ca-certificates python3-venv \
    && rm -rf /var/lib/apt/lists/* \
    && python3 -m venv /opt/maxsi-ai
ARG CCTV_AI_RUNTIME=cpu
ENV CCTV_AI_RUNTIME=$CCTV_AI_RUNTIME
RUN if [ "$CCTV_AI_RUNTIME" = intel ]; then \
        apt-get update && apt-get install -y --no-install-recommends intel-opencl-icd && rm -rf /var/lib/apt/lists/*; \
    fi \
    && case "$CCTV_AI_RUNTIME" in \
        cpu) package=onnxruntime==1.22.1 ;; \
        intel) package=onnxruntime-openvino==1.22.0 ;; \
        nvidia) package='onnxruntime-gpu[cuda,cudnn]==1.22.0' ;; \
        nvidia-tensorrt) package='onnxruntime-gpu[cuda,cudnn]==1.22.0' ;; \
        *) exit 2 ;; \
    esac \
    && if [ "${CCTV_AI_RUNTIME#nvidia}" != "$CCTV_AI_RUNTIME" ]; then set -- 'nvidia-cudnn-cu12==9.10.1.4'; else set --; fi \
    && /opt/maxsi-ai/bin/pip install --no-cache-dir "$package" 'Pillow>=10,<13' "$@" \
    && if [ "$CCTV_AI_RUNTIME" = nvidia-tensorrt ]; then /opt/maxsi-ai/bin/pip install --no-cache-dir 'tensorrt-cu12==10.9.0.34'; fi
COPY --from=build /maxsi-nvr /usr/local/bin/maxsi-nvr
COPY ai_worker.py /usr/local/lib/maxsi-nvr/ai_worker.py
COPY fonts/Inter-OFL.txt /usr/share/doc/maxsi-nvr/Inter-OFL.txt
CMD ["maxsi-nvr"]
