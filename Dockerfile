# syntax=docker/dockerfile:1

# Stage 1: Build FFmpeg statically
FROM alpine:3.23 AS ffmpeg-builder
ENV PATH="/usr/lib/ccache:$PATH"
ENV CCACHE_DIR=/root/.ccache
RUN --mount=type=cache,target=/var/cache/apk \
    apk add --no-cache \
    build-base \
    yasm \
    nasm \
    git \
    coreutils \
    pkgconf \
    zlib-dev \
    zlib-static \
    xz-dev \
    xz-static \
    opus-dev \
    libxml2-dev \
    libxml2-static \
    ccache
WORKDIR /src
RUN git clone --depth 1 https://git.ffmpeg.org/ffmpeg.git
WORKDIR /src/ffmpeg
RUN --mount=type=cache,target=/root/.ccache \
    ./configure \
      --disable-everything \
      --disable-doc \
      --disable-network \
      --disable-autodetect \
      --enable-static \
      --pkg-config-flags="--static" \
      --extra-ldflags="-static" \
      --extra-libs="-lstdc++ -lm -lz -llzma" \
      --enable-libxml2 \
      --enable-protocol=file,pipe \
      --enable-filter=scale,aresample,loudnorm,dynaudnorm,ebur128,aformat \
      --enable-demuxer=mp4,matroska,flac,ogg,dash \
      --enable-muxer=mp4,matroska,flac,ogg,opus,dash,wav,null \
      --enable-decoder=hevc,h264,av1,vp9,aac,ac3,eac3,dca,truehd,mlp,flac,opus,mp3,vorbis,pcm_s16le,pcm_s16be,pcm_s24le,pcm_s24be,pcm_s32le,pcm_f32le \
      --enable-encoder=aac,flac,opus,ac3,eac3,dca,truehd,pcm_s16le,pcm_s24le,pcm_s32le \
      --enable-parser=h264,hevc,av1,vp9,aac,flac,opus,ac3,eac3,dca,truehd && \
    make clean && \
    make -j$(nproc) && \
    strip ffmpeg ffprobe

# Stage 2: Build Go Backend
FROM golang:1.23-alpine AS go-builder
WORKDIR /build
COPY backend/go.mod ./
RUN go mod download || true
COPY backend/ .
RUN go mod tidy && \
    CGO_ENABLED=0 go build -ldflags="-s -w" -o server .

# Stage 3: Build Android TV APK
FROM ghcr.io/cirruslabs/android-sdk:36 AS android-builder
WORKDIR /android

ARG BACKEND_IP
ARG BACKEND_PORT
ARG RELEASE=yes
ARG KEYSTORE_PASSWORD
ARG KEY_ALIAS
ARG KEY_PASSWORD
ENV BACKEND_IP=${BACKEND_IP}
ENV BACKEND_PORT=${BACKEND_PORT}
ENV RELEASE=${RELEASE}
ENV KEYSTORE_FILE=/tmp/signing/signing.keystore
ENV KEYSTORE_PASSWORD=${KEYSTORE_PASSWORD}
ENV KEY_ALIAS=${KEY_ALIAS}
ENV KEY_PASSWORD=${KEY_PASSWORD}

RUN apt-get update && apt-get install -y wget unzip curl build-essential && rm -rf /var/lib/apt/lists/*
RUN wget -q https://services.gradle.org/distributions/gradle-8.5-bin.zip && \
    unzip -q gradle-8.5-bin.zip -d /opt && \
    rm gradle-8.5-bin.zip
ENV PATH=${PATH}:/opt/gradle-8.5/bin:/root/.cargo/bin
ENV ANDROID_NDK_VERSION=27.2.12479018
COPY frontend/ .
RUN chmod +x build.sh
RUN yes | sdkmanager --licenses > /dev/null
# Build libdovi_jni.so (arm64-v8a + armeabi-v7a for 32-bit Android TV like Xiaomi TV Box S 3rd Gen)
RUN sdkmanager "ndk;${ANDROID_NDK_VERSION}" > /dev/null && \
    curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --default-toolchain stable --profile minimal && \
    rustup target add aarch64-linux-android armv7-linux-androideabi && \
    cargo install cargo-ndk --locked && \
    ANDROID_NDK_HOME="${ANDROID_SDK_ROOT}/ndk/${ANDROID_NDK_VERSION}" \
      cargo ndk -t arm64-v8a -t armeabi-v7a -o /android/app/src/main/jniLibs build \
      --release --manifest-path /android/rust/dovi_jni/Cargo.toml
# Include per-host signing keystore if present (LICENSE guarantees COPY succeeds when absent)
COPY LICENSE ds-store/signing.keystor[e] /tmp/signing/
RUN ./build.sh

# Stage 4: Runtime Environment
FROM alpine:latest
WORKDIR /app

# Install runtime dependencies and libraries required for official ADB
# Note: tzdata is added here to sync container time with host/env
# ADDED tini for process management and clean instant shutdowns!
RUN apk add --no-cache ca-certificates grep jq libgcc gcompat wget unzip tzdata tini flac

# Download and install official Android SDK platform-tools adb binary
RUN wget -q https://dl.google.com/android/repository/platform-tools-latest-linux.zip && \
    unzip -q platform-tools-latest-linux.zip platform-tools/adb && \
    install -m 755 platform-tools/adb /usr/local/bin/adb && \
    rm -rf platform-tools platform-tools-latest-linux.zip

RUN mkdir -p /app/public

# Copy custom static ffmpeg binaries from builder stage
COPY --from=ffmpeg-builder /src/ffmpeg/ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg-builder /src/ffmpeg/ffprobe /usr/local/bin/ffprobe

COPY --from=go-builder /build/server /app/server
COPY --from=android-builder /android/app/build/outputs/apk/output.apk /app/public/DirectStreamer.apk

COPY adb_manager.sh /app/adb_manager.sh
RUN chmod +x /app/adb_manager.sh

EXPOSE 8282

# Start tini to pass signals to the process group, triggering instant shutdowns
ENTRYPOINT ["/sbin/tini", "-g", "--"]
