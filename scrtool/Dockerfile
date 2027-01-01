FROM mcr.microsoft.com/playwright:v1.50.0-noble

ENV DEBIAN_FRONTEND=noninteractive \
    ANDROID_HOME=/opt/android-sdk \
    ANDROID_SDK_ROOT=/opt/android-sdk \
    PATH="/opt/android-sdk/cmdline-tools/latest/bin:/opt/android-sdk/platform-tools:/opt/android-sdk/emulator:${PATH}"

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    openjdk-17-jdk-headless \
    unzip \
    && rm -rf /var/lib/apt/lists/*

# Install Android cmdline-tools, platform-tools, emulator, and Android TV x86_64 system image
RUN mkdir -p "${ANDROID_HOME}/cmdline-tools" \
    && curl -fsSL https://dl.google.com/android/repository/commandlinetools-linux-11076708_latest.zip -o /tmp/cmdline-tools.zip \
    && unzip -q /tmp/cmdline-tools.zip -d "${ANDROID_HOME}/cmdline-tools" \
    && mv "${ANDROID_HOME}/cmdline-tools/cmdline-tools" "${ANDROID_HOME}/cmdline-tools/latest" \
    && rm /tmp/cmdline-tools.zip \
    && yes | sdkmanager --licenses > /dev/null \
    && sdkmanager "platform-tools" "emulator" "system-images;android-36;android-tv;x86_64" \
    && avdmanager create avd -n tv_1080p -k "system-images;android-36;android-tv;x86_64" -d "tv_1080p" --force

WORKDIR /scrtool
RUN npm init -y > /dev/null && npm install --no-save playwright@1.50.0
COPY capture.sh /scrtool/capture.sh
RUN chmod +x /scrtool/capture.sh

VOLUME ["/output"]

CMD ["/scrtool/capture.sh"]
