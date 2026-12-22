# Homebrew formula for Beam's commands. The tap's copy (eyadsibai/homebrew-tap,
# Formula/rimokon.rb) is this file with the release's url and sha256 filled in;
# .github/workflows/release.yml does that for each tag.
class Rimokon < Formula
  desc "Control LG, Samsung, Android/Google and DLNA TVs and network speakers"
  homepage "https://github.com/eyadsibai/beam-tv"
  url "https://github.com/eyadsibai/beam-tv/archive/refs/tags/v0.0.0.tar.gz"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  license "MIT"
  head "https://github.com/eyadsibai/beam-tv.git", branch: "main"

  # The same programs as the AUR package and the Nix flake; docs/install.md says what each is for
  depends_on "go" => :build
  depends_on "ffmpeg"

  def install
    tools = %w[rimokon beam cast dlna]
    libexec.install ".local"
    bin_dir = libexec/".local/bin"
    # The checked-out CLI may retain bridge links in .local/bin.
    rm_f [bin_dir/"beam", bin_dir/"rimokon"]
    cd "core" do
      flags = "-s -w"
      flags += " -X github.com/eyadsibai/beam-tv/core/internal/version.release=v#{version}" unless build.head?
      system "go", "build", *std_go_args(output: bin_dir/"rimokon", ldflags: flags), "./cmd/beam"
    end
    ln_s "rimokon", bin_dir/"beam"
    rm bin_dir/"tv-screen" # Linux only (Hyprland, Sunshine)
    tools.each { |t| bin.install_symlink bin_dir/t }

    # Tab completion: bash-completion loads a file per command, so each links to beam's
    completions = libexec/".local/share"
    bash_completion.install completions/"bash-completion/completions/beam"
    (tools - ["beam"]).each { |t| bash_completion.install_symlink bash_completion/"beam" => t }
    zsh_completion.install completions/"zsh/site-functions/_beam"
    zsh_completion.install_symlink zsh_completion/"_beam" => "_rimokon"
    fish_completion.install (tools - ["rimokon"]).map { |t| ".config/fish/completions/#{t}.fish" }
    fish_completion.install_symlink fish_completion/"beam.fish" => "rimokon.fish"
    rm_r [completions/"bash-completion", completions/"zsh"] # the links left there point at nothing now
    pkgshare.install "examples", "skills"
    unless (pkgshare/"skills/rimokon").directory?
      mv pkgshare/"skills/beam", pkgshare/"skills/rimokon"
      ln_s "rimokon", pkgshare/"skills/beam"
    end
    # The remote app, Linux only (a Quickshell app: beam remote --window, beam cast --window).
    # beam finds it at ../../../share/beam-tv/apps/linux from libexec/.local/bin.
    if OS.linux?
      rm "apps/linux/open-window"
      (pkgshare/"apps").install "apps/linux"
      (pkgshare/"apps/linux").install_symlink bin_dir/"beam" => "open-window"
    end
  end

  def caveats
    <<~EOS
      Find and pair your TVs and speakers:
        rimokon setup

      When macOS asks about incoming connections, allow rimokon so the TV can
      fetch the file.

      Optional: install yt-dlp to list YouTube search results or extract web links
      for casting:
        brew install yt-dlp

      The menu-bar app: brew install --cask eyadsibai/tap/rimokon

      Let an AI agent drive Beam: in Claude Code, /plugin marketplace add eyadsibai/beam-tv
      then /plugin install beam@beam-tv (or copy #{opt_pkgshare}/skills/beam
      into your agent's skills folder).
    EOS
  end

  test do
    ENV["HOME"] = testpath.to_s
    ENV["XDG_CONFIG_HOME"] = (testpath/"config").to_s
    ENV["XDG_STATE_HOME"] = (testpath/"state").to_s
    ENV["BEAM_NO_DISCOVERY"] = "1"
    # Only Beam and FFmpeg on PATH, even when the build host has yt-dlp or Python.
    ENV["PATH"] = "#{bin}:#{Formula["ffmpeg"].opt_bin}"
    assert_match(/(?:beam|rimokon) help <command>/, shell_output("#{bin}/rimokon help"))
    assert_equal shell_output("#{bin}/rimokon version"), shell_output("#{bin}/beam version")
    assert_match "cast play", shell_output("#{bin}/cast --help")
    assert_match "dlna seek", shell_output("#{bin}/dlna --help")
    [bin/"beam-core", libexec/".local/bin/beam-core"].each do |retired|
      refute(retired.exist? || retired.symlink?)
    end
    %w[beam cast dlna].each do |t|
      assert_equal (libexec/".local/bin/rimokon").realpath, (bin/t).realpath
    end
    system bin/"rimokon", "tvs"
    system bin/"beam", "--complete", "tvs"
    assert_match "YouTube search needs yt-dlp", shell_output("#{bin}/beam youtube search rain 2>&1", 1)
    assert_match "_beam", (bash_completion/"cast").read
    assert_path_exists fish_completion/"beam.fish"
    assert_path_exists fish_completion/"rimokon.fish"
  end
end
