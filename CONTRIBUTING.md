# Contributing to AndroidAgy

Use Go 1.24 or newer for the backend and JDK 17 with Android SDK 35 for the Android app. Follow the [build guide](README.md#构建) to install the Android toolchain on Windows.

## Changes and tests

- Describe the user-visible behavior and how to reproduce or verify it in your pull request. Include both Go and Android changes when adding a field to the [wire protocol](docs/ARCHITECTURE.md).
- Format changed Go files with **gofmt** and run **go test ./... -v**. Use fixtures or an isolated Antigravity profile for tests that write conversations.
- Run **.\scripts\build-backend.ps1** before **.\scripts\build-android.ps1** when changing the Android client. The Android build includes a live test using the local bridge and agy.
- Keep Android usable without Google Play Services, ML Kit, or Firebase. Test both relay and direct mode if your change affects pairing, WebSockets, or attachments.

## Private files and fixtures

Use example.com and documentation IPs such as **203.0.113.42** in fixtures and examples. Keep relay enrollment keys, private deployment config, real host information, runtime state, Android signing files, and generated APKs out of your changes. Check the diff for credentials and local paths before sharing logs or screenshots.

By contributing, you agree to license your changes under the [MIT License](LICENSE).
