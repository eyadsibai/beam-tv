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

      # The Go core (core/): one program, beam-core, that dlna and beam run. Standard library only,
      # so there's nothing to vendor.
      beamCore = { lib, stdenv, buildGoModule, python3, jq, dbus, ffmpeg-headless }:
        buildGoModule {
          pname = "beam-core";
          inherit version;
          src = lib.cleanSource ./.;
          modRoot = "core";
          vendorHash = null;
          ldflags = [ "-s" "-w" ];
          # The tests' simulated TVs (core/cmd/*-sim): built and tested, not shipped
          postInstall = ''
            rm $out/bin/atv-sim $out/bin/heos-sim $out/bin/lg-sim $out/bin/musiccast-sim $out/bin/samsung-sim $out/bin/sonos-sim
          '';
          # go test compares the Python-compatible helpers with python3 itself, and runs the
          # bash beam (core/internal/contract), which needs jq; on Linux the D-Bus client's tests
          # start a session bus of their own (dbus-daemon); the caster's link rules are tried
          # against the real ffmpeg
          nativeCheckInputs = [ python3 jq ffmpeg-headless ] ++ lib.optionals stdenv.hostPlatform.isLinux [ dbus ];
          # The media keys' suite runs the Python mpris.py until beam mpris is in Go (#290), and
          # that needs uv and a download, which the build can't have: it's left out until then
          excludedPackages = [ "internal/contract/mpris" ];
          # Without one of them its tests fail, rather than skip and leave the build green
          env.BEAM_CONTRACT_STRICT = "1";
          # They need a network of their own; a builder that can't give one (macOS) runs none of them
          env.BEAM_TEST_OWN_NETWORK = "0";
          __darwinAllowLocalNetworking = true;
          meta = {
            description = "Beam's Go core (dlna)";
            homepage = "https://github.com/eyadsibai/beam-tv";
            license = lib.licenses.mit;
            mainProgram = "beam-core";
            platforms = systems;
          };
        };

      # ffmpeg-headless: every encoder and filter cast uses (VA-API, NVENC, x264, x265,
      # subtitles) without ffplay's GUI libraries, and the build yt-dlp already pulls in.
      package = { lib, stdenvNoCC, makeWrapper, bash, python3, uv, jq, ffmpeg-headless, yt-dlp
                , coreutils, findutils, gnugrep, gnused, gawk, iproute2, openssl, procps, util-linux, beam-core }:
        stdenvNoCC.mkDerivation {
          pname = "beam-tv";
          inherit version;
          src = lib.cleanSource ./.;

          nativeBuildInputs = [ makeWrapper ];
          # patchShebangs points the scripts at these (env -S uv run ... included)
          buildInputs = [ bash python3 uv ];

          postPatch = ''
            patchShebangs --host .local/bin
          '';

          doCheck = true;
          # The tests start HTTP servers on 127.0.0.1, which the macOS sandbox blocks otherwise
          __darwinAllowLocalNetworking = true;
          # openssl: test_screen_setup makes the stand-in Sunshine's certificates with it;
          # procps: test_beam_web looks for the pipes left running with pgrep
          nativeCheckInputs = [ python3 jq openssl procps ];
          # On Linux the tests run in a network of their own, where no connection out is given
          # one of the ports Sunshine needs (beam screen refuses to start while one is taken):
          # the sandbox's own network can't be told so. unshare and ip by path, so the tests'
          # PATH stays as it was.
          checkPhase = let
            ownNetwork = lib.optionalString stdenvNoCC.hostPlatform.isLinux
              "UNSHARE=${util-linux}/bin/unshare IP=${iproute2}/bin/ip sh tests/own-network.sh";
          in ''
            runHook preCheck
            export BEAM_NO_DISCOVERY=1   # no test looks for devices on a network (CONTRIBUTING.md)
            ${ownNetwork} python3 -B -m unittest discover -s tests
            # The same contract tests, against the Go beam-core
            BEAM_IMPL=go BEAM_CORE=${beam-core}/bin/beam-core ${ownNetwork} python3 -B -m unittest discover -s tests/contract
            runHook postCheck
          '';

          installPhase = ''
            runHook preInstall

            # The scripts find their shared modules at ../share/beam next to their
            # real path, so they live together and $out/bin holds wrappers for them.
            lib=$out/lib/beam-tv
            # The uv scripts' locks sit beside them: uv runs a script with the versions in
            # <script>.lock next to the path it's given, which here is $lib/bin's
            for f in .local/bin/*; do
              case $f in *.lock) install -Dm644 -t $lib/bin "$f" ;; *) install -Dm755 -t $lib/bin "$f" ;; esac
            done
            # Every shared file (modules, mpris.py's lock, and data), not caches
            find .local/share/beam -maxdepth 1 -type f ! -name '*.pyc' \
              -exec install -Dm644 -t $lib/share/beam {} +
            ${lib.optionalString stdenvNoCC.hostPlatform.isDarwin ''
              rm $lib/bin/tv-screen # Linux only (Hyprland, Sunshine)
            ''}

            # share/beam/mpris.py is a uv script: uv fetches its few Python libraries, at the
            # versions in its lock, the first time it runs. Point it at Nix's Python,
            # since the Pythons uv downloads don't run on NixOS.
            # beam runs its sibling tools (beam-core, cast, ...) by name, so this package's
            # bin comes first. The basic tools come last on PATH, so they're there for
            # the systemd units (whose PATH has no Nix profile) without replacing the user's.
            tools=$(cd $lib/bin && ls | grep -v '\.lock$')
            for t in $tools; do
              f=$lib/bin/$t
              makeWrapper "$f" "$out/bin/''${f##*/}" \
                --prefix PATH : $out/bin:${lib.makeBinPath [ bash python3 uv jq ffmpeg-headless yt-dlp ]} \
                --suffix PATH : ${lib.makeBinPath ([ coreutils findutils gnugrep gnused gawk ]
                  ++ lib.optional stdenvNoCC.hostPlatform.isLinux iproute2)} \
                --set-default UV_PYTHON ${python3}/bin/python3 \
                --set-default UV_PYTHON_DOWNLOADS never
            done
            # dlna, cast and beam run beam-core when it's beside them (not a command of its own: $tools was listed before)
            ln -s ${beam-core}/bin/beam-core $lib/bin/beam-core
            # The bash and zsh completions read ../share/beam/tvcommon.py next to beam
            mkdir -p $out/share && ln -s $lib/share/beam $out/share/beam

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
