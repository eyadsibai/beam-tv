# Homebrew formula for Beam's commands. The tap's copy (eyadsibai/homebrew-tap,
# Formula/beam-tv.rb) is this file with the release's url and sha256 filled in;
# .github/workflows/release.yml does that for each tag.
class BeamTv < Formula
  desc "Control LG, Samsung, Android/Google and DLNA TVs and network speakers"
  homepage "https://github.com/eyadsibai/beam-tv"
  url "https://github.com/eyadsibai/beam-tv/archive/refs/tags/v0.0.0.tar.gz"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  license "MIT"
  head "https://github.com/eyadsibai/beam-tv.git", branch: "main"

  # The same programs as the AUR package and the Nix flake; docs/install.md says what each is for
  depends_on "go" => :build
  depends_on "bash"
  depends_on "ffmpeg"
  depends_on "jq"
  depends_on "python@3.13"
  depends_on "uv"
  depends_on "yt-dlp"

  def install
    tools = %w[beam lgtv samsungtv androidtv cectv cast dlna]
    # The same layout install.sh links: the tools find ../share/beam beside them (with
    # chromecast.py, a uv script: uv fetches pychromecast for Google Cast when first used)
    libexec.install ".local"
    bin_dir = libexec/".local/bin"
    # beam needs bash 4+ and cast Python 3.11+; macOS's own are older
    python = Formula["python@3.13"].opt_bin/"python3.13"
    inreplace bin_dir/"beam" do |s|
      s.gsub! "#!/usr/bin/env bash", "#!#{Formula["bash"].opt_bin}/bash"
      s.gsub! "${BEAM_PYTHON:-python3}", "${BEAM_PYTHON:-#{python}}"
    end
    %w[cast cectv].each do |t|
      inreplace bin_dir/t, "#!/usr/bin/env python3", "#!#{python}"
    end
    # dlna is a small sh script that runs the Go beam-core beside it (its Python version
    # is the fallback when there's none), and beam runs it for the commands Go has
    inreplace bin_dir/"dlna", "${BEAM_PYTHON:-python3}", "${BEAM_PYTHON:-#{python}}"
    cd "core" do
      system "go", "build", *std_go_args(output: bin_dir/"beam-core", ldflags: "-s -w"), "./cmd/beam-core"
    end
    rm bin_dir/"tv-screen" # Linux only (Hyprland, Sunshine)
    tools.each do |t|
      # A uv script reads its lock (the versions CI tested) beside the path uv is given, so
      # those run the real file through a small script, not a link
      if (bin_dir/"#{t}.lock").exist?
        bin.write_exec_script bin_dir/t
      else
        bin.install_symlink bin_dir/t
      end
    end

    # Tab completion: bash-completion loads a file per command, so each links to beam's
    completions = libexec/".local/share"
    bash_completion.install completions/"bash-completion/completions/beam"
    (tools - ["beam"]).each { |t| bash_completion.install_symlink bash_completion/"beam" => t }
    zsh_completion.install completions/"zsh/site-functions/_beam"
    fish_completion.install tools.map { |t| ".config/fish/completions/#{t}.fish" }
    rm_r [completions/"bash-completion", completions/"zsh"] # the links left there point at nothing now
    pkgshare.install "examples", "skills"
    # The remote app, Linux only (a Quickshell app: beam remote --window, beam cast --window).
    # beam finds it at ../../../share/beam-tv/apps/linux from libexec/.local/bin.
    (pkgshare/"apps").install "apps/linux" if OS.linux?
  end

  def caveats
    <<~EOS
      Find and pair your TVs and speakers:
        beam setup

      The first time cast serves a video, macOS asks whether python3 may accept
      incoming connections: allow it, or the TV can't fetch the file.

      The menu-bar app: brew install --cask eyadsibai/tap/beam

      Let an AI agent drive Beam: in Claude Code, /plugin marketplace add eyadsibai/beam-tv
      then /plugin install beam@beam-tv (or copy #{opt_pkgshare}/skills/beam
      into your agent's skills folder).
    EOS
  end

  test do
    assert_match "beam setup", shell_output("#{bin}/beam help")
    assert_match "cast play", shell_output("#{bin}/cast --help")
    # dlna is the Go beam-core's
    assert_match "dlna seek", shell_output("#{libexec}/.local/bin/beam-core dlna --help")
    assert_match "dlna seek", shell_output("#{bin}/dlna --help")
    # and the Go beam is in it
    assert_match(/^Tools: .*\bbeam\b/, shell_output("#{libexec}/.local/bin/beam-core --help"))
    ENV["HOME"] = testpath
    system bin/"beam", "tvs"
    assert_match "_beam", (bash_completion/"lgtv").read
    assert_path_exists fish_completion/"beam.fish"
    assert_path_exists libexec/".local/bin/lgtv.lock"
    assert_path_exists libexec/".local/share/beam/mpris.py.lock"
  end
end
