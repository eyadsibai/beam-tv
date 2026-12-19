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
      version = "0-unstable-${nixpkgs.lib.substring 0 8 (self.lastModifiedDate or "19700101")}";

      # The Go program (core/): one program, beam, with compatibility names. Standard library only,
      # so there's nothing to vendor.
      beamCore = { lib, stdenv, buildGoModule, python3, jq, dbus, iproute2, ffmpeg-headless, openssl, gitMinimal }:
        buildGoModule {
          pname = "beam";
          inherit version;
          src = lib.cleanSource ./.;
          modRoot = "core";
          vendorHash = null;
          ldflags = [ "-s" "-w" ];
          # Match release builds and their Linux getent resolver fallback.
          env.CGO_ENABLED = "0";
          # The tests' simulated TVs (core/cmd/*-sim): built and tested, not shipped
          postInstall = ''
            ln -s beam $out/bin/beam-core
            rm $out/bin/*-sim $out/bin/contract-shards
          '';
          # go test compares the Python-compatible helpers with python3 itself, and runs the
          # Go contracts; on Linux the D-Bus client's tests
          # start a session bus of their own (dbus-daemon); the caster's link rules are tried
          # against the real ffmpeg; the Cast simulator makes a TLS key with openssl
          # and the discovery lab (contract.Lab) makes its network with ip
          # The release gate's historical-tag fixture creates local Git history.
          nativeCheckInputs = [ python3 jq ffmpeg-headless openssl gitMinimal ] ++ lib.optionals stdenv.hostPlatform.isLinux [ dbus iproute2 ];
          # Without one of them its tests fail, rather than skip and leave the build green
          env.BEAM_CONTRACT_STRICT = "1";
          # They need a network of their own; a builder that can't give one (macOS) runs none of them
          env.BEAM_TEST_OWN_NETWORK = "0";
          __darwinAllowLocalNetworking = true;
          meta = {
            description = "Beam's Go program";
            homepage = "https://github.com/eyadsibai/beam-tv";
            license = lib.licenses.mit;
            mainProgram = "beam";
            platforms = systems;
          };
        };

      # ffmpeg-headless: every encoder and filter cast uses (VA-API, NVENC, x264, x265,
      # subtitles) without ffplay's GUI libraries. yt-dlp is optional and found on the user's PATH.
      package = { lib, stdenvNoCC, makeBinaryWrapper, bashInteractive, python3, jq, ffmpeg-headless, gitMinimal
                , coreutils, iproute2, openssl, procps, util-linux, beam-core
                , go, dbus }:
        stdenvNoCC.mkDerivation {
          pname = "beam-tv";
          inherit version;
          src = lib.cleanSource ./.;

          nativeBuildInputs = [ makeBinaryWrapper ];
          doCheck = true;
          # The tests start HTTP servers on 127.0.0.1, which the macOS sandbox blocks otherwise
          __darwinAllowLocalNetworking = true;
          # openssl: the Python simulators make their certificates with it (tests/sim/simcommon.py);
          # procps: test_emulator_script's StartTests look at the emulator's arguments with ps
          # bashInteractive: the completion tests require Bash's complete and compgen builtins.
          # gitMinimal: the checkout installer and CI plan tests use local Git operations.
          nativeCheckInputs = [ bashInteractive python3 jq ffmpeg-headless gitMinimal openssl procps go ];
          # On Linux the tests run in a network of their own, where no connection out is given
          # one of the ports Sunshine needs (beam screen refuses to start while one is taken):
          # the sandbox's own network can't be told so. unshare and ip by path, so the tests'
          # PATH stays as it was.
          checkPhase = let
            ownNetwork = lib.optionalString stdenvNoCC.hostPlatform.isLinux
              "UNSHARE=${util-linux}/bin/unshare IP=${iproute2}/bin/ip sh tests/own-network.sh";
          in ''
            runHook preCheck
            ln -s ${beam-core}/bin/beam .local/bin/beam
            export BEAM_BIN=${beam-core}/bin/beam
            export BEAM_SIM_DIR="$TMPDIR/beam-simulators" GOCACHE="$TMPDIR/beam-go-cache"
            # The wrapper has no C compiler, and some Python checks run Go directly.
            export CGO_ENABLED=0 GOPROXY=off GOTOOLCHAIN=local
            sh .github/stage-test-simulators.sh "$BEAM_SIM_DIR"
            export BEAM_NO_DISCOVERY=1   # no test looks for devices on a network (CONTRIBUTING.md)
            ${ownNetwork} python3 -B -m unittest discover -s tests
            # The remaining Python test harness, against the installed Go beam
            ${ownNetwork} python3 -B -m unittest discover -s tests/contract
            # The Go suites require a private network namespace, which they create on Linux.
            # Keep the Go suites' dbus-daemon and ip scoped to this command.
            ${lib.optionalString stdenvNoCC.hostPlatform.isLinux ''
              BEAM_BIN=${beam-core}/bin/beam BEAM_CONTRACT_STRICT=1 BEAM_TEST_OWN_NETWORK=1 \
                PATH="${lib.makeBinPath [ dbus iproute2 ]}:$PATH" \
                CGO_ENABLED=0 GOCACHE="$TMPDIR/beam-go-cache" GOPROXY=off GOTOOLCHAIN=local \
                ${go}/bin/go -C core test -count=1 -v ./internal/contract/...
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
            tools="beam cast dlna${lib.optionalString stdenvNoCC.hostPlatform.isLinux " tv-screen"}"
            for t in beam-core $tools; do
              [ "$t" = beam ] || ln -s beam $lib/bin/$t
              makeWrapper "$lib/bin/$t" "$out/bin/$t" \
                --prefix PATH : $out/bin:${lib.makeBinPath [ ffmpeg-headless ]} \
                --suffix PATH : ${lib.makeBinPath [ coreutils ]} \
                ${lib.optionalString stdenvNoCC.hostPlatform.isLinux ''--set-default BEAM_APP_DIR "$out/share/beam-tv/apps/linux"''}
            done

            # Tab completion (bash-completion loads a file per command, so each links to beam's)
            bashc=$out/share/bash-completion/completions
            install -Dm644 .local/share/bash-completion/completions/beam $bashc/beam
            for t in $tools; do [ $t = beam ] || ln -s beam $bashc/$t; done
            install -Dm644 .local/share/zsh/site-functions/_beam $out/share/zsh/site-functions/_beam
            for t in $tools; do
              install -Dm644 .config/fish/completions/$t.fish $out/share/fish/vendor_completions.d/$t.fish
            done

            share=$out/share/beam-tv
            install -Dm644 -t $share/examples examples/config
            install -Dm644 -t $share/examples/scenes examples/scenes/*
            # The agent skill, for AI agents to drive Beam (copy it into the agent's skills folder)
            install -Dm644 -t $share/skills/beam skills/beam/SKILL.md
            install -Dm644 -t $share/doc README.md LICENSE

            ${lib.optionalString stdenvNoCC.hostPlatform.isLinux ''
              # The remote app: beam remote --window runs Quickshell
              # (qs) from the PATH. Not a dependency here: Quickshell is a whole Qt desktop
              # toolkit, there already on Omarchy and other Quickshell desktops.
              mkdir -p $share/apps
              cp -r apps/linux $share/apps/linux
              ln -sfn ../../../../lib/beam-tv/bin/beam $share/apps/linux/open-window
              # Omarchy bar plugin: per user, copied in by the user
              mkdir -p $share/omarchy-plugin
              cp -r .config/omarchy/plugins/eyad.beam/. $share/omarchy-plugin/
              # systemd user units
              install -Dm644 -t $out/share/systemd/user \
                examples/systemd/lgtv-devmode-renew.{service,timer} examples/systemd/beam-mpris.service
              substituteInPlace $out/share/systemd/user/*.service --replace-fail '%h/.local/bin/beam' "$out/bin/beam"
            ''}

            runHook postInstall
          '';

          meta = {
            description = "Control LG, Samsung, Android/Google and DLNA TVs, Sonos, HEOS and MusicCast speakers and casting";
            homepage = "https://github.com/eyadsibai/beam-tv";
            license = lib.licenses.mit;
            mainProgram = "beam";
            platforms = systems;
          };
        };
    in
    {
      overlays.default = final: _prev: {
        beam-core = final.callPackage beamCore { };
        beam-tv = final.callPackage package { beam-core = final.callPackage beamCore { }; };
      };

      packages = forAllSystems (pkgs: rec {
        beam-core = pkgs.callPackage beamCore { };
        beam-tv = pkgs.callPackage package { inherit beam-core; };
        default = beam-tv;
      });

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = "${self.packages.${pkgs.stdenv.hostPlatform.system}.default}/bin/beam";
          meta.description = "Beam's command line";
        };
      });

      checks = forAllSystems (pkgs: {
        beam-tv = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      });

      formatter = forAllSystems (pkgs: pkgs.nixpkgs-fmt);
    };
}
