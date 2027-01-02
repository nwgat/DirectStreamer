# syntax=docker/dockerfile:1

ARG FFMPEG_IMAGE=ffmpeg-export
ARG FFMPEG_VERSION=n8.1.4

# Stage 1: Build FFmpeg statically
FROM alpine:3.23 AS ffmpeg-builder
ARG FFMPEG_VERSION
ENV PATH="/usr/lib/ccache/bin:${PATH}"
ENV CCACHE_DIR=/root/.ccache
ENV CCACHE_SLOPPINESS=time_macros
RUN --mount=type=cache,target=/var/cache/apk \
    apk add --update --cache-dir=/var/cache/apk \
    build-base \
    yasm \
    nasm \
    curl \
    coreutils \
    pkgconf \
    zlib-dev \
    zlib-static \
    xz-dev \
    xz-static \
    libxml2-dev \
    libxml2-static \
    ccache
WORKDIR /src
RUN curl -fsSL "https://github.com/FFmpeg/FFmpeg/archive/refs/tags/${FFMPEG_VERSION}.tar.gz" \
    | tar -xz -C /src && \
    mv /src/FFmpeg-* /src/ffmpeg
WORKDIR /src/ffmpeg
RUN --mount=type=cache,target=/root/.ccache \
    ./configure \
      --cc="ccache /usr/bin/gcc" \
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
      --enable-demuxer=mp4,matroska,flac,ogg,dash,image2,mjpeg,jpeg_pipe,png_pipe,webp_pipe \
      --enable-muxer=mp4,matroska,flac,ogg,opus,dash,wav,null,image2 \
      --enable-decoder=hevc,h264,av1,vp9,aac,ac3,eac3,dca,truehd,mlp,flac,opus,mp3,vorbis,pcm_s16le,pcm_s16be,pcm_s24le,pcm_s24be,pcm_s32le,pcm_f32le,mjpeg,png,webp \
      --enable-encoder=aac,flac,opus,ac3,eac3,dca,truehd,pcm_s16le,pcm_s24le,pcm_s32le,mjpeg \
      --enable-parser=h264,hevc,av1,vp9,aac,flac,opus,ac3,eac3,dca,truehd && \
    make -j$(nproc) && \
    strip ffmpeg ffprobe

# Minimal export stage for publishing/pulling prebuilt static FFmpeg binaries
FROM scratch AS ffmpeg-export
COPY --from=ffmpeg-builder /src/ffmpeg/ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg-builder /src/ffmpeg/ffprobe /usr/local/bin/ffprobe

# Resolves to local ffmpeg-export by default, or skips Stage 1 when FFMPEG_IMAGE points to a prebuilt registry image
FROM ${FFMPEG_IMAGE} AS ffmpeg-source

# Stage 2: Build Go Backend
FROM golang:1.23-alpine AS go-builder
WORKDIR /build
COPY backend/go.mod backend/go.su[m] ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download || true
COPY backend/ .
ARG GIT_COMMIT=unknown
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod tidy && \
    CGO_ENABLED=0 go build -ldflags="-s -w -X main.gitCommit=${GIT_COMMIT}" -o server .

# Stage 3a: Build libdovi_jni.so (arm64-v8a + armeabi-v7a) in parallel with Gradle/FFmpeg/Go
FROM ghcr.io/cirruslabs/android-sdk:36 AS rust-dovi-builder
WORKDIR /rust/dovi_jni
ENV ANDROID_NDK_VERSION=27.2.12479018
ENV PATH="/root/.cargo/bin:${PATH}"
RUN yes | sdkmanager --licenses > /dev/null && \
    sdkmanager "ndk;${ANDROID_NDK_VERSION}" > /dev/null && \
    curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --default-toolchain stable --profile minimal && \
    rustup target add aarch64-linux-android armv7-linux-androideabi
COPY frontend/rust/dovi_jni/ .
# Build both Android ABIs directly via NDK clang linkers (avoids compiling cargo-ndk from source)
RUN --mount=type=cache,target=/root/.cargo/registry \
    --mount=type=cache,target=/root/.cargo/git \
    --mount=type=cache,target=/rust-target,sharing=locked \
    NDK_BIN=$(echo "${ANDROID_SDK_ROOT:-$ANDROID_HOME}/ndk/${ANDROID_NDK_VERSION}/toolchains/llvm/prebuilt"/*/bin) && \
    CARGO_TARGET_DIR=/rust-target \
    CARGO_TARGET_AARCH64_LINUX_ANDROID_LINKER="${NDK_BIN}/aarch64-linux-android26-clang" \
    CARGO_TARGET_AARCH64_LINUX_ANDROID_RUSTFLAGS="-C link-arg=-Wl,-z,max-page-size=16384" \
    CARGO_TARGET_ARMV7_LINUX_ANDROIDEABI_LINKER="${NDK_BIN}/armv7a-linux-androideabi26-clang" \
    CC_aarch64_linux_android="${NDK_BIN}/aarch64-linux-android26-clang" \
    AR_aarch64_linux_android="${NDK_BIN}/llvm-ar" \
    CC_armv7_linux_androideabi="${NDK_BIN}/armv7a-linux-androideabi26-clang" \
    AR_armv7_linux_androideabi="${NDK_BIN}/llvm-ar" \
    cargo build --release \
      --target aarch64-linux-android \
      --target armv7-linux-androideabi && \
    mkdir -p /out/jniLibs/arm64-v8a /out/jniLibs/armeabi-v7a && \
    cp /rust-target/aarch64-linux-android/release/libdovi_jni.so /out/jniLibs/arm64-v8a/ && \
    cp /rust-target/armv7-linux-androideabi/release/libdovi_jni.so /out/jniLibs/armeabi-v7a/

# Stage 3b: Build Android TV APK
FROM ghcr.io/cirruslabs/android-sdk:36 AS android-builder
WORKDIR /android

RUN wget -q https://services.gradle.org/distributions/gradle-8.5-bin.zip && \
    unzip -q gradle-8.5-bin.zip -d /opt && \
    rm gradle-8.5-bin.zip
ENV PATH="${PATH}:/opt/gradle-8.5/bin"
RUN yes | sdkmanager --licenses > /dev/null

# Copy Gradle/Android app sources only so Rust edits don't invalidate these layers
COPY frontend/build.gradle.kts frontend/settings.gradle.kts frontend/gradle.properties frontend/build.sh ./
RUN chmod +x build.sh
COPY frontend/app/ ./app/
COPY --from=rust-dovi-builder /out/jniLibs /android/app/src/main/jniLibs
# Include per-host signing keystore if present (LICENSE guarantees COPY succeeds when absent)
COPY LICENSE ds-stor[e]/signing.keystor[e] /tmp/signing/

# Declare runtime/signing ARGs late so changing IP/port/RELEASE/keystore never busts toolchain or Rust layers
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

RUN --mount=type=cache,target=/root/.gradle/caches,sharing=locked \
    --mount=type=cache,target=/root/.gradle/wrapper \
    ./build.sh

# Stage 4: Runtime Environment
FROM alpine:3.23
WORKDIR /app

# Install runtime dependencies and libraries required for official ADB
# Note: tzdata is added here to sync container time with host/env
# ADDED tini for process management and clean instant shutdowns!
RUN --mount=type=cache,target=/var/cache/apk \
    apk add --update --cache-dir=/var/cache/apk ca-certificates grep jq libgcc gcompat wget tzdata tini flac

# Reuse official Android SDK platform-tools adb binary already present in android-builder
COPY --from=android-builder /opt/android-sdk-linux/platform-tools/adb /usr/local/bin/adb

RUN mkdir -p /app/public

# Copy custom static ffmpeg binaries from local builder or prebuilt FFMPEG_IMAGE
COPY --from=ffmpeg-source /usr/local/bin/ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg-source /usr/local/bin/ffprobe /usr/local/bin/ffprobe

COPY --from=go-builder /build/server /app/server
COPY --from=android-builder /android/app/build/outputs/apk/output.apk /app/public/DirectStreamer.apk

COPY adb_manager.sh /app/adb_manager.sh
RUN chmod +x /app/adb_manager.sh

EXPOSE 8282

# Start tini to pass signals to the process group, triggering instant shutdowns
ENTRYPOINT ["/sbin/tini", "-g", "--"]
