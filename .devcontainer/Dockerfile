FROM mcr.microsoft.com/devcontainers/base:ubuntu24.04

# Wails v3 uses GTK4 + WebKitGTK 6.0 on Linux. desktop-lite adds the
# virtual display separately; no host X11/Wayland sockets are required.
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        build-essential \
        pkg-config \
        libgtk-4-dev \
        libwebkitgtk-6.0-dev \
        dbus-x11 \
        ca-certificates \
    && rm -rf /var/lib/apt/lists/*
