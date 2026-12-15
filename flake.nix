{
  description = "Natcatty Native";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  # The same MyGo release the third_party/mygo submodule pins. A submodule's
  # contents are not part of a git flake's source, so the package takes the
  # tree from this input and overlays it in place of the empty gitlink.
  inputs.mygo = {
    url = "github:egoist/mygo/v0.10.0";
    flake = false;
  };

  outputs =
    { self, nixpkgs, mygo }:
    let
      systems = [
        "aarch64-darwin"
        "aarch64-linux"
        "x86_64-linux"
      ];

      forAllSystems = nixpkgs.lib.genAttrs systems;

      # nixpkgs still packages Go 1.27.3. This module needs 1.27.4: the
      # in-process Tailscale provider is pinned at v1.104.7, whose go.mod
      # requires Go >= 1.27.4, and 1.27.4 is the first release with the net/http
      # fix for GO-2026-6859. Build that patch release from the official source
      # until nixpkgs ships it, then this falls back to the packaged Go.
      goFor =
        pkgs:
        let
          packaged = if pkgs ? go_1_27 then pkgs.go_1_27 else pkgs.go;
        in
        if nixpkgs.lib.versionAtLeast packaged.version "1.27.4" then
          packaged
        else
          packaged.overrideAttrs (_: _: {
            version = "1.27.4";
            src = pkgs.fetchurl {
              url = "https://go.dev/dl/go1.27.4.src.tar.gz";
              hash = "sha256-c8+4VxrsDAEXdofbhxY9Rqog6XeWcncokaoXZU2aYJk=";
            };
          });

      mkPackage =
        pkgs:
        let
          buildGoModule =
            (if pkgs ? buildGo127Module then pkgs.buildGo127Module else pkgs.buildGoModule).override {
              go = goFor pkgs;
            };
        in
        buildGoModule {
          pname = "natcatty";
          version = "0.1.0";
          # The submodule is a gitlink here, not content: supply the pinned
          # MyGo tree from the flake input and apply the same patches the
          # checkout applies, so the package builds the phone host natcatty
          # actually ships.
          src = pkgs.runCommand "natcatty-src" { } ''
            cp -R ${./.} $out
            chmod -R u+w $out
            rm -rf $out/third_party/mygo
            cp -R ${mygo} $out/third_party/mygo
            chmod -R u+w $out/third_party/mygo
            for p in $out/patches/mygo/*.patch; do
              patch -p1 -d $out/third_party/mygo < "$p"
            done
          '';

          vendorHash = "sha256-PwID9+7n6fvFRxkGt+/+3w1DUhWbbK0YumgSqxS5YmM=";
          subPackages = [ "." ];
          env.CGO_ENABLED = "0";
          # The Wallpaper decoder ships as the pure-Go gen2brain/webp one;
          # without the tag the library would dlopen a system libwebp.
          tags = [ "nodynamic" ];
          ldflags = [
            "-s"
            "-w"
          ];

          postInstall = ''
            # MyGo resolves its manifest and transport clients beside the executable.
            cp mygo.json CHANGELOG.md "$out/bin/"

            # Stage each declared app-directory package's runtime closure, the
            # same way the release tooling does. Staging writes its declaration
            # to a scratch file: the committed declaration must match it
            # exactly, and the staged tree must match that declaration.
            staged="$(mktemp -d)"
            go run ./internal/tools/pluginstage -src plugins/notes \
              -root "$staged/root" -expected "$staged/plugins.expected.json"
            cmp resources/plugins.expected.json "$staged/plugins.expected.json"
            go run ./internal/tools/pluginstage -src plugins/notes \
              -root "$staged/root" -expected resources/plugins.expected.json \
              -check-stale

            cp -R resources "$out/bin/"
            mkdir -p "$out/bin/plugins"
            cp -R "$staged/root/plugins/." "$out/bin/plugins/"
            cp resources/plugins.expected.json "$out/bin/plugins.expected.json"
          '';

          meta = {
            description = "Native desktop terminal and connection manager";
            homepage = "https://github.com/mslxl/natcatty";
            mainProgram = "natcatty";
            platforms = systems;
          };
        };

      packages = forAllSystems (
        system:
        let
          pkgs = import nixpkgs { inherit system; };
          package = mkPackage pkgs;
        in
        {
          default = package;
          natcatty = package;
        }
      );

      # Fail closed if the derivation stopped shipping a staged package or the
      # declaration that describes it.
      checks = forAllSystems (
        system:
        let
          pkgs = import nixpkgs { inherit system; };
          package = self.packages.${system}.default;
        in
        {
          plugins = pkgs.runCommand "natcatty-plugin-package-check" { } ''
            set -eu
            test -s ${package}/bin/plugins.expected.json
            found=0
            for dir in ${package}/bin/plugins/*/; do
              found=1
              test -s "$dir/plugin.toml"
              test -s "$dir/plugin.wasm"
              test -s "$dir/package.sha256"
            done
            test "$found" = 1
            touch $out
          '';
        }
      );

      devShells = forAllSystems (
        system:
        let
          pkgs = import nixpkgs { inherit system; };
          go = goFor pkgs;
          # Plugin language toolchains. The flake.lock pins nixpkgs and these
          # attributes pin the exact majors the SDK supports:
          #   TinyGo 0.43.0, Zig 0.16.0, clang 21.1.8, wasm-ld/LLD 21.1.8,
          #   binaryen 133 (wasm-opt). Do not replace these with host binaries.
          languageToolchains = [
            pkgs.tinygo
            pkgs.zig_0_16
            pkgs.clang
            pkgs.lld
            pkgs.binaryen
          ];
          # The cc-wrapper injects macOS hardening flags such as
          # -fzero-call-used-regs, which wasm32 rejects. The samples use the
          # same pinned LLVM without the wrapper; the wrapper still serves
          # native builds.
          clangUnwrapped = pkgs.llvmPackages.clang-unwrapped;

          # The SDK licenses are accepted globally for this shell only; the
          # default shell keeps unconfigured nixpkgs.
          androidPkgs = import nixpkgs {
            inherit system;
            config = {
              android_sdk.accept_license = true;
              allowUnfree = true;
            };
          };

          # A writable AVD home is resolved in the shell hook: the SDK itself
          # comes from the nix store and is read-only, but AVDs must be created
          # at runtime.

          androidPackages = androidPkgs.androidenv.composeAndroidPackages {
            platformVersions = [ "36" ];
            # AGP 8.12, which MyGo's Gradle host uses, asks for Build-Tools
            # 35.0.0 by default; keeping 37.0.0 as well leaves the newer
            # tools available without changing what Gradle resolves.
            buildToolsVersions = [ "35.0.0" "37.0.0" ];
            # Emulator ABIs. `armeabi-v7a` is a Go/NDK target name, not an
            # emulator image ABI, so only the emulator ABI is listed here.
            abiVersions = [ "arm64-v8a" ];
            systemImageTypes = [ "google_apis" ];
            includeSystemImages = true;
            includeEmulator = true;
            # cgo builds for Android need the NDK. androidenv exposes it as
            # `ndk-bundle` (which is why `androidPkgs.ndk` does not exist) and
            # links it into the SDK as both `ndk/<version>` and `ndk-bundle`.
            includeNDK = true;
            extraLicenses = [
              "android-sdk-license"
              "android-sdk-preview-license"
            ];
          };
          androidSdk = androidPackages.androidsdk;
        in
        {
          default = pkgs.mkShell {
            packages = [
              go
              pkgs.gopls
              pkgs.just
              # The Note WebView is reproducible at Node 24.22.2; Node is a
              # build input only and never enters the app or plugin package.
              pkgs.nodejs_24
              # The picture decoders in ui/terminal/lensview call libjpeg and
              # libwebp through cgo, so a drawing block can show the rows of an
              # image that is still arriving (and the usable part of a
              # truncated file) instead of waiting for the last byte. The
              # headers and pkg-config files come from the dev outputs.
              pkgs.libjpeg.dev
              pkgs.libwebp
              pkgs.pkg-config
            ] ++ languageToolchains;
            env = {
              CGO_ENABLED = "1";
              NATCATTY_CLANG = "${clangUnwrapped}/bin/clang";
              NATCATTY_WASM_LD = "${pkgs.lld}/bin/wasm-ld";
              # A plain `nix develop` is the documented place to run the
              # language-SDK build test, so a missing pinned tool fails it.
              NATCATTY_REQUIRE_LANGUAGE_SDKS = "1";
              # libjpeg-turbo's pkg-config name is libjpeg; both are found
              # through the default search path the dev outputs install into.
              PKG_CONFIG_PATH = pkgs.lib.makeSearchPath "lib/pkgconfig" [
                pkgs.libjpeg.dev
                pkgs.libwebp
              ];
            };
            shellHook = ''
              # The Wallpaper decoder must be the pure-Go gen2brain/webp one;
              # without this tag the library dlopens a system libwebp at run
              # time instead of using its transpiled decoder.
              export GOFLAGS="''${GOFLAGS:+$GOFLAGS }-tags=nodynamic"
              # The language samples build with the pinned tools above. These
              # versions are part of the SDK contract documented in sdk/README.md.
              echo "natcatty plugin toolchains: $(tinygo version | cut -d' ' -f3), zig $(zig version), $(clang --version | head -n1)"
            '';
          };

          # iOS needs no packaged SDK: Xcode is the toolchain, and nix only
          # supplies Go. DEVELOPER_DIR pins the Xcode the simulator tools must
          # come from.
          ios = pkgs.mkShell {
            packages = [
              go
              pkgs.just
            ];
            env = {
              CGO_ENABLED = "1";
            };
            shellHook = ''
              # nixpkgs' xcbuild setup hook points DEVELOPER_DIR and SDKROOT at
              # the packaged macOS SDK, which makes xcrun unable to find the
              # iphonesimulator SDK. Phone work must use the host Xcode, so
              # override both after the setup hook has run.
              unset SDKROOT
              export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
              # The Wallpaper decoder must be the pure-Go gen2brain/webp one.
              export GOFLAGS="''${GOFLAGS:+$GOFLAGS }-tags=nodynamic"
              echo "iOS dev shell — Xcode: $(xcodebuild -version 2>/dev/null | head -1)"
              echo "boot a simulator: scripts/dev/ios-boot.sh   stop: scripts/dev/ios-stop.sh"
            '';
          };

          # Android SDK, emulator and a system image come from nix so every
          # machine gets the same toolchain. AVDs live outside the store.
          android = pkgs.mkShell {
            packages = [
              go
              pkgs.just
              # MyGo's Gradle host asks for a Java 17 toolchain in every
              # module (jvmToolchain(17)); Gradle matches that request by
              # language version, so a newer JDK alone cannot satisfy it.
              androidPkgs.jdk17
              androidSdk
            ];
            env = {
              CGO_ENABLED = "1";
              ANDROID_HOME = "${androidSdk}/libexec/android-sdk";
              ANDROID_SDK_ROOT = "${androidSdk}/libexec/android-sdk";
              # Point cgo at the NDK linked into the SDK above; the version is
              # resolved from the same derivation, so it never drifts.
              ANDROID_NDK_HOME = "${androidSdk}/libexec/android-sdk/ndk/${androidPackages.ndk-bundle.version}";
              ANDROID_NDK_ROOT = "${androidSdk}/libexec/android-sdk/ndk/${androidPackages.ndk-bundle.version}";
            };
            shellHook = ''
              # AVDs and avdmanager's config live in the checkout, not the
              # read-only nix store, so resolve them from wherever the shell
              # was entered.
              export ANDROID_AVD_HOME="$PWD/.dev/avd"
              export ANDROID_USER_HOME="$PWD/.dev/android-home"
              mkdir -p "$ANDROID_AVD_HOME" "$ANDROID_USER_HOME"
              # The Wallpaper decoder must be the pure-Go gen2brain/webp one.
              export GOFLAGS="''${GOFLAGS:+$GOFLAGS }-tags=nodynamic"
              echo "Android dev shell — $(adb version | head -1)"
              echo "boot an emulator: scripts/dev/android-boot.sh   stop: scripts/dev/android-stop.sh"
            '';
          };
        }
      );

      programModule =
        {
          config,
          lib,
          pkgs,
          ...
        }:
        let
          cfg = config.programs.natcatty;
        in
        {
          options.programs.natcatty = {
            enable = lib.mkEnableOption "Natcatty";
            package = lib.mkOption {
              type = lib.types.package;
              default = self.packages.${pkgs.system}.default;
              defaultText = lib.literalExpression "self.packages.\${pkgs.system}.default";
              description = "Natcatty package to install.";
            };
          };

          config = lib.mkIf cfg.enable {
            environment.systemPackages = [ cfg.package ];
          };
        };
    in
    {
      inherit packages devShells checks;

      nixosModules = {
        default = programModule;
        natcatty = programModule;
      };

      darwinModules = {
        default = programModule;
        natcatty = programModule;
      };
    };
}
