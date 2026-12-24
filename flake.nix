{
  description = "Beam: control LG, Samsung, Android/Google and DLNA TVs, Sonos, HEOS and MusicCast speakers and casting from the command line";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    # nixpkgs dropped Intel Macs after 26.05: they get that release's last branch
    nixpkgs-x86_64-darwin.url = "github:NixOS/nixpkgs/nixpkgs-26.05-darwin";
  };

  outputs = { self, nixpkgs, nixpkgs-x86_64-darwin }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      nixpkgsFor = system: if system == "x86_64-darwin" then nixpkgs-x86_64-darwin else nixpkgs;
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f (nixpkgsFor system).legacyPackages.${system});
      # A flake can't see its tag: the release is the newest one with notes, and the commit follows it
      release = with nixpkgs.lib; removeSuffix ".md" (removePrefix "v" (builtins.head
        (builtins.sort (a: b: builtins.compareVersions a b > 0) (builtins.attrNames (builtins.readDir ./docs/release-notes)))));
      version = "${release}+${self.shortRev or (self.dirtyShortRev or "devel")}";

      # The Go program (core/): one program, beam, with compatibility names. The pinned TOML dependency is
      # vendored in core/vendor for an offline build.
      beamCore = { lib, stdenv, buildGoModule, bashInteractive, jq, dbus, iproute2, util-linux, ffmpeg-headless, openssl, gitMinimal, lsof, procps, nodejs, fish, zsh, yt-dlp
                 , tested ? false }:
        buildGoModule ({
          pname = "beam";
          inherit version;
          src = lib.cleanSource ./.;
          modRoot = "core";
          vendorHash = null;
          ldflags = [ "-s" "-w" "-X" "github.com/eyadsibai/rimokon/core/internal/version.release=v${version}" ];
          # Match release builds and their Linux getent resolver fallback.
          env.CGO_ENABLED = "0";
          # Installing builds the program and no more: its tests take 20 minutes or more, and some go by
          # the clock, which a slow or busy computer fails. The flake's checks run them.
          doCheck = tested;
          # The caster's contracts take about 10 minutes on a hosted runner, where go test ends a
          # package by itself
          checkFlags = [ "-timeout=30m" ];
          # The tests' simulated TVs (core/cmd/*-sim): built and tested, not shipped
          postInstall = ''
            rm $out/bin/*-sim $out/bin/contract-shards
            # Go names the program after its folder, cmd/rimokon; the packages take it as beam
            mv $out/bin/rimokon $out/bin/beam
          '';
          # The Go tests replay frozen compatibility fixtures and run the native contracts.
          # The D-Bus client's strict tests on Linux and Darwin
          # start a session bus of their own (dbus-daemon); the caster's link rules are tried
          # against the real ffmpeg; the Cast simulator makes a TLS key with openssl
          # and the discovery lab (contract.Lab) makes its network with ip
          # The release gate's historical-tag fixture creates local Git history.
          # The Darwin caster tests inspect their own socket holders and processes.
          # bashInteractive: the native completion checks need complete and compgen.
          # yt-dlp: the caster's contracts try Beam's arguments and JSON reading on the real one.
          nativeCheckInputs = [ bashInteractive jq ffmpeg-headless openssl gitMinimal nodejs fish zsh yt-dlp ]
            ++ lib.optionals stdenv.hostPlatform.isLinux [ dbus iproute2 ]
            ++ lib.optionals stdenv.hostPlatform.isDarwin [ lsof procps dbus ];
          # Without one of them its tests fail, rather than skip and leave the build green
          env.RIMOKON_CONTRACT_STRICT = "1";
          # They need a network of their own; a builder that can't give one (macOS) runs none of them
          env.RIMOKON_TEST_OWN_NETWORK = "0";
          # Linux's builder gives one, so they run here too. The settings' full-disk test mounts a
          # disk of its own with util-linux's unshare and mount, by path: util-linux stays off the
          # tests' PATH
          env.RIMOKON_TEST_UNSHARE = lib.optionalString stdenv.hostPlatform.isLinux "${util-linux}/bin/unshare";
          env.RIMOKON_TEST_MOUNT = lib.optionalString stdenv.hostPlatform.isLinux "${util-linux}/bin/mount";
          __darwinAllowLocalNetworking = true;
          meta = {
            description = "Beam's Go program";
            homepage = "https://github.com/eyadsibai/rimokon";
            license = lib.licenses.mit;
            mainProgram = "beam";
            platforms = systems;
          };
        } // lib.optionalAttrs stdenv.hostPlatform.isLinux linuxCoreChecks
          // lib.optionalAttrs stdenv.hostPlatform.isDarwin (darwinCoreChecks procps));

      # ffmpeg-headless: every encoder and filter cast uses (VA-API, NVENC, x264, x265,
      # subtitles) without ffplay's GUI libraries. yt-dlp is optional and found on the user's PATH.
      package = { lib, stdenvNoCC, makeBinaryWrapper, bashInteractive, jq, ffmpeg-headless, gitMinimal, nodejs, fish, zsh, yt-dlp
                , coreutils, iproute2, openssl, procps, util-linux, beam-core
                , go, dbus, glibc ? null, tested ? false }:
        stdenvNoCC.mkDerivation {
          pname = "rimokon";
          inherit version;
          src = lib.cleanSource ./.;

          nativeBuildInputs = [ makeBinaryWrapper ];
          # As with beam-core: the checks' one is tested, against the same beam-core that's installed
          doCheck = tested;
          # The tests start HTTP servers on 127.0.0.1, which the macOS sandbox blocks otherwise
          __darwinAllowLocalNetworking = true;
          # procps: native emulator launcher tests inspect their own process arguments with ps
          # bashInteractive: the completion tests require Bash's complete and compgen builtins.
          # gitMinimal: the checkout installer and CI plan tests use local Git operations.
          # Node, Fish and Zsh run the actual frontend and shell completion fixtures.
          # yt-dlp: the caster's contracts try Beam's arguments and JSON reading on the real one.
          nativeCheckInputs = [ bashInteractive jq ffmpeg-headless gitMinimal openssl procps go nodejs fish zsh yt-dlp ];
          # On Linux the tests run in a network of their own, where no connection out is given
          # one of the ports Sunshine needs (beam screen refuses to start while one is taken):
          # the sandbox's own network can't be told so. unshare and ip by path, so the tests'
          # PATH stays as it was.
          checkPhase = let
            ownNetwork = lib.optionalString stdenvNoCC.hostPlatform.isLinux
              "RIMOKON_TEST_OWN_NETWORK=1 UNSHARE=${util-linux}/bin/unshare IP=${iproute2}/bin/ip sh tests/own-network.sh";
          in ''
            runHook preCheck
            ln -s ${beam-core}/bin/beam .local/bin/beam
            export RIMOKON_BIN=${beam-core}/bin/beam
            export GOCACHE="$TMPDIR/beam-go-cache"
            # The wrapper has no C compiler. Native checks are offline.
            export CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local
            export BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1
            command -v node >/dev/null
            command -v fish >/dev/null
            command -v zsh >/dev/null
            command -v ffmpeg >/dev/null
            command -v ffprobe >/dev/null
            bash -c 'type complete compgen >/dev/null'
            # The previous wrapper unit witnesses now run natively.
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/ci ./internal/installer
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/cli -run '^(TestRetiredLog(CorpusCLI|StoredSecretsCLI|WriteThenReadCLI|BundleCLI)|TestStandaloneDebugSwitchAppliesToLogAndQuietCommands|TestExampleScenesUseBeamCommands)$'
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/web -run '^TestPage_(ThePagePlaysALinkFromEitherButton|ListsAreRebuiltOnlyWhenTheyChange)$'
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/shared/castv2 -run '^(TestGoldenFrameCoverage|TestGoldenFrames|TestCodecRandomRoundTrips|TestCodecTruncatedAndFixedWidthFields|TestBadFrames|TestUnknownFieldsSkipped)$'
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/sim/heos -run '^(TestRemovedPlayerIsRefusedAndLosesState|TestAddedPlayerAnswers|TestStateForAbsentPlayerIsRefused)$'
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/sim/roku -run '^(TestParity_Recorded|TestECP|TestSet_WhatTheOtherTook)$'
            ${ownNetwork} ${go}/bin/go -C core test -count=1 -v ./internal/shared/youtube -run '^TestLinkCases$'
            # The Go suites require a private network namespace, which they create on Linux.
            # Keep the Go suites' dbus-daemon and ip scoped to this command. The settings'
            # full-disk test mounts a disk of its own with util-linux's unshare and mount, by path,
            # as the rest of util-linux stays off the tests' PATH.
            ${lib.optionalString stdenvNoCC.hostPlatform.isLinux ''
              RIMOKON_BIN=${beam-core}/bin/beam RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 \
                RIMOKON_TEST_UNSHARE=${util-linux}/bin/unshare RIMOKON_TEST_MOUNT=${util-linux}/bin/mount \
                PATH="${lib.makeBinPath [ dbus iproute2 ]}:$PATH" \
                CGO_ENABLED=0 GOCACHE="$TMPDIR/beam-go-cache" GOPROXY=off GOTOOLCHAIN=local \
                ${go}/bin/go -C core test -timeout 30m -count=1 -v ./internal/contract/...
            ''}
            runHook postCheck
          '';

          installPhase = ''
            runHook preInstall

            # The actual program and its compatibility paths. Each wrapper executes
            # the corresponding name, so the Go program sees the right basename.
            lib=$out/lib/beam-tv
            mkdir -p $lib/bin
            ln -s ${beam-core}/bin/beam $lib/bin/beam
            ln -s ${beam-core}/bin/beam $lib/bin/rimokon
            tools="rimokon beam cast dlna${lib.optionalString stdenvNoCC.hostPlatform.isLinux " tv-screen"}"
            for t in $tools; do
              [ "$t" = beam ] || [ "$t" = rimokon ] || ln -s beam $lib/bin/$t
              makeWrapper "$lib/bin/$t" "$out/bin/$t" \
                --prefix PATH : $out/bin:${lib.makeBinPath [ ffmpeg-headless ]} \
                --suffix PATH : ${lib.makeBinPath ([ coreutils ] ++ lib.optionals stdenvNoCC.hostPlatform.isLinux [ glibc.getent ])} \
                ${lib.optionalString stdenvNoCC.hostPlatform.isLinux ''--set-default BEAM_APP_DIR "$out/share/beam-tv/apps/linux"''}
            done

            # Tab completion (bash-completion loads a file per command, so each links to beam's)
            bashc=$out/share/bash-completion/completions
            install -Dm644 .local/share/bash-completion/completions/beam $bashc/beam
            for t in $tools; do [ $t = beam ] || ln -s beam $bashc/$t; done
            install -Dm644 .local/share/zsh/site-functions/_beam $out/share/zsh/site-functions/_beam
            ln -s _beam $out/share/zsh/site-functions/_rimokon
            for t in $tools; do
              [ "$t" != rimokon ] || continue
              install -Dm644 .config/fish/completions/$t.fish $out/share/fish/vendor_completions.d/$t.fish
            done

            ln -s beam.fish $out/share/fish/vendor_completions.d/rimokon.fish

            share=$out/share/beam-tv
            install -Dm644 -t $share/examples examples/config.toml
            install -Dm644 -t $share/examples/scenes examples/scenes/*
            # The agent skill, for AI agents to drive Beam (copy it into the agent's skills folder)
            skill=skills/rimokon/SKILL.md
            [ -f "$skill" ] || skill=skills/beam/SKILL.md
            install -Dm644 -t $share/skills/beam "$skill"
            ln -s beam $share/skills/rimokon
            ln -s beam-tv $out/share/rimokon
            ln -s beam-tv $out/lib/rimokon
            install -Dm644 -t $share/doc README.md LICENSE

            ${lib.optionalString stdenvNoCC.hostPlatform.isLinux ''
              # The remote app: beam remote --window runs Quickshell
              # (qs) from the PATH. Not a dependency here: Quickshell is a whole Qt desktop
              # toolkit, there already on Omarchy and other Quickshell desktops.
              mkdir -p $share/apps
              cp -r apps/linux $share/apps/linux
              ln -sfn ../../../../lib/beam-tv/bin/beam $share/apps/linux/open-window
              desktop=.local/share/applications/rimokon.desktop
              if [ -f "$desktop" ]; then
                install -Dm644 "$desktop" $out/share/applications/rimokon.desktop
              fi
              # Omarchy bar plugin: per user, copied in by the user
              mkdir -p $share/omarchy-plugin
              plugin=.config/omarchy/plugins/eyad.rimokon
              [ -d "$plugin" ] || plugin=.config/omarchy/plugins/eyad.beam
              cp -r "$plugin"/. $share/omarchy-plugin/
              # systemd user units
              install -Dm644 -t $out/share/systemd/user \
                examples/systemd/lgtv-devmode-renew.{service,timer} examples/systemd/rimokon-mpris.service
              substituteInPlace $out/share/systemd/user/lgtv-devmode-renew.service --replace-fail '%h/.local/bin/beam' "$out/bin/rimokon"
              substituteInPlace $out/share/systemd/user/rimokon-mpris.service --replace-fail '%h/.local/bin/rimokon' "$out/bin/rimokon"
              ln -s rimokon-mpris.service $out/share/systemd/user/beam-mpris.service
            ''}

            runHook postInstall
          '';

          doInstallCheck = stdenvNoCC.hostPlatform.isLinux;
          installCheckPhase = lib.optionalString stdenvNoCC.hostPlatform.isLinux ''
            runHook preInstallCheck
            test -x ${glibc.getent}/bin/getent || { echo "glibc getent executable is missing" >&2; exit 1; }
            # makeBinaryWrapper embeds the actual suffix in the executable.
            grep -aFq ${glibc.getent}/bin "$out/bin/beam" || { echo "getent is missing from Beam wrapper PATH" >&2; exit 1; }
            # Check the packaged executable can run in the sandbox. AI_ADDRCONFIG
            # makes ahostsv4 fail on a network with only loopback.
            ${glibc.getent}/bin/getent --version >/dev/null
            runHook postInstallCheck
          '';

          meta = {
            description = "Control LG, Samsung, Android/Google and DLNA TVs, Sonos, HEOS and MusicCast speakers and casting";
            homepage = "https://github.com/eyadsibai/rimokon";
            license = lib.licenses.mit;
            mainProgram = "rimokon";
            platforms = systems;
          };
        };

      # nixpkgs' phase runs go test for one package after another. The tests bring networks and
      # folders of their own, so Linux runs the packages side by side, as many as Nix gives cores
      # (--cores), and as CI's go job does. Every package still runs, after a failure too.
      # As in nixpkgs' phase, no -trimpath: tests find their files through the source's path.
      linuxCoreChecks = {
        checkPhase = ''
          runHook preCheck
          export GOFLAGS="''${GOFLAGS//-trimpath/}"
          go test -count=1 -vet=off -p "$NIX_BUILD_CORES" -ldflags="''${ldflags[*]}" ''${checkFlags[*]} ./...
          runHook postCheck
        '';
      };

      # Let Go select every applicable package: the standard directory walker
      # also sees Linux-only emulator tests and stops at the first actual test
      # failure. Keep native Mac package tests serial; report per-test timings.
      # The directed E2E fixture needs a ps executable visible to Nix builders.
      darwinCoreChecks = procps: {
        checkPhase = ''
          runHook preCheck
          export GOFLAGS="''${GOFLAGS//-trimpath/}"
          export RIMOKON_TEST_PS="${procps}/bin/ps"
          go test -count=1 -v -vet=off -p 1 -ldflags="''${ldflags[*]}" ./...
          runHook postCheck
        '';
      };

      # macOS cannot create the private network used by Linux's Go contracts.
      # Check the actual Nix-built executable in a dedicated local-only sandbox.
      # It is an explicit flake check (`nix flake check --option sandbox relaxed`)
      # and mandatory in the native Mac package CI. Ordinary wrapper builds can
      # use the default Nix settings, without requiring a custom sandbox profile.
      darwinDlnaCheck = { stdenvNoCC, lib, go, bashInteractive, jq, procps, beam-core, writeText }:
        let sandboxWitness = writeText "beam-darwin-dlna-sandbox-witness" "the sandbox must deny a new read";
        in stdenvNoCC.mkDerivation {
          pname = "beam-darwin-dlna-check";
          inherit version;
          src = lib.cleanSource ./.;
          dontConfigure = true;
          dontBuild = true;
          doCheck = true;
          nativeCheckInputs = [ go bashInteractive jq procps ];
          __darwinAllowLocalNetworking = true;
          # The contract runner checks the denied read and denied no-data UDP
          # connect before executing Beam. With sandboxing disabled it fails
          # closed: a Darwin builder must enable the custom profile with
          # sandbox = relaxed (Nix rejects custom profiles in strict mode).
          sandboxProfile = ''
            (deny file-read-data (literal "${sandboxWitness}"))
            (deny network-outbound)
            (allow network-outbound (remote ip "localhost:*"))
            (deny network-bind)
            (allow network-bind (local ip "localhost:*"))
            (deny network-inbound)
            ; Nix's Darwin sandbox requires this rule for listen(). The
            ; separate bind rule restricts listeners to local sockets.
            (allow network-inbound (local ip "*:*"))
            (deny mach-lookup (global-name "com.apple.mDNSResponder"))
            ; Terminal timeout diagnostics can still use the system ps.
            (allow file-read* process-exec (literal "/bin/ps"))
          '';
          checkPhase = ''
            runHook preCheck
            export BEAM_NO_DISCOVERY=1 CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local GOCACHE="$TMPDIR/beam-go-cache"
            export RIMOKON_TEST_PS="${procps}/bin/ps"
            echo "Darwin DLNA artifact: ${beam-core}/bin/beam"
            RIMOKON_BIN=${beam-core}/bin/beam RIMOKON_CONTRACT_STRICT=1 RIMOKON_NIX_DARWIN_WITNESS=${sandboxWitness} \
              ${go}/bin/go -C core test -count=1 -v ./internal/contract/dlna
            runHook postCheck
          '';
          installPhase = ''
            mkdir -p "$out"
            touch "$out/passed"
          '';
        };

    in
    {
      overlays.default = final: _prev: {
        beam-core = final.callPackage beamCore { };
        rimokon = final.callPackage package { beam-core = final.callPackage beamCore { }; };
        beam-tv = final.rimokon;
      };

      packages = forAllSystems (pkgs: rec {
        beam-core = pkgs.callPackage beamCore { };
        rimokon = pkgs.callPackage package { inherit beam-core; };
        beam-tv = rimokon;
        default = rimokon;
      });

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = "${self.packages.${pkgs.stdenv.hostPlatform.system}.default}/bin/rimokon";
          meta.description = "Beam's command line";
        };
      });

      checks = forAllSystems (pkgs: {
        # The Go tests of the source, then the contracts against the very program that's installed
        beam-core = pkgs.callPackage beamCore { tested = true; };
        beam-tv = pkgs.callPackage package {
          beam-core = self.packages.${pkgs.stdenv.hostPlatform.system}.beam-core;
          tested = true;
        };
      } // pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isDarwin {
        beam-darwin-dlna = pkgs.callPackage darwinDlnaCheck {
          beam-core = self.packages.${pkgs.stdenv.hostPlatform.system}.beam-core;
        };
      });

      formatter = forAllSystems (pkgs: pkgs.nixpkgs-fmt);
    };
}
