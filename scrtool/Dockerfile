FROM golang:1.23-alpine AS backend
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -o /out/ds-server .

FROM mcr.microsoft.com/playwright:v1.50.0-noble

ENV DEBIAN_FRONTEND=noninteractive \
    ANDROID_HOME=/opt/android-sdk \
    ANDROID_SDK_ROOT=/opt/android-sdk \
    PATH="/opt/android-sdk/cmdline-tools/latest/bin:/opt/android-sdk/platform-tools:/opt/android-sdk/emulator:/opt/gradle-8.11.1/bin:${PATH}"

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    openjdk-17-jdk-headless \
    unzip \
    && rm -rf /var/lib/apt/lists/*

# Install Gradle 8.11.1 for building the Android TV APK
RUN curl -fsSL https://services.gradle.org/distributions/gradle-8.11.1-bin.zip -o /tmp/gradle.zip \
    && unzip -q /tmp/gradle.zip -d /opt \
    && rm /tmp/gradle.zip

# Install Android cmdline-tools, platform-tools, build-tools, platform 36, emulator, and Android TV x86_64 image
RUN mkdir -p "${ANDROID_HOME}/cmdline-tools" \
    && curl -fsSL https://dl.google.com/android/repository/commandlinetools-linux-11076708_latest.zip -o /tmp/cmdline-tools.zip \
    && unzip -q /tmp/cmdline-tools.zip -d "${ANDROID_HOME}/cmdline-tools" \
    && mv "${ANDROID_HOME}/cmdline-tools/cmdline-tools" "${ANDROID_HOME}/cmdline-tools/latest" \
    && rm /tmp/cmdline-tools.zip \
    && yes | sdkmanager --licenses > /dev/null \
    && sdkmanager "platform-tools" "build-tools;36.0.0" "platforms;android-36" "emulator" "system-images;android-36;android-tv;x86_64" \
    && avdmanager create avd -n tv_1080p -k "system-images;android-36;android-tv;x86_64" -d "tv_1080p" --force

# Copy built ds-server backend binary
COPY --from=backend /out/ds-server /usr/local/bin/ds-server

# Build Android TV client APK pointing at emulator host alias (10.0.2.2:8282)
WORKDIR /src/frontend
COPY frontend/ ./
RUN BACKEND_IP=10.0.2.2 BACKEND_PORT=8282 bash ./build.sh \
    && mkdir -p /scrtool \
    && cp app/build/outputs/apk/release/app-release.apk /scrtool/ds-client.apk \
    && rm -rf /src/frontend

WORKDIR /scrtool
RUN npm init -y > /dev/null && npm install --no-save playwright@1.50.0
COPY scrtool/capture.sh /scrtool/capture.sh
RUN chmod +x /scrtool/capture.sh

VOLUME ["/output"]

CMD ["/scrtool/capture.sh"]
