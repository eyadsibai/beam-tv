"""Stand-ins for ffprobe, ffmpeg and yt-dlp, for the caster's contract tests
(tests/contract/caster_harness.py). `media_tools.py FOLDER TOOL ARGS...` notes the run in
FOLDER/runs (one JSON line: tool, args, and stdin for yt-dlp) and does what FOLDER/plan.json says:

  "probe": {file name: answer}    what ffprobe prints about a file: {"format": .., "streams": ..},
                                  or {"fails": "stderr text"}. A file not named is VIDEO below.
  "link": answer                  what yt-dlp prints about a link (its -j JSON), or {"fails": ..}
  "encoders": [names]             the hardware encoders whose trial works
  "stream": {...}                 what ffmpeg writes for the TV, to its stdout:
                                    "bytes": how many (STREAM_BYTES), then it ends, exit 0
                                    "fails": [arguments]: with one of these, stderr and exit 1, no output
                                    "hold": true: once it has written them it goes on running
  "subs": text                    the .srt it makes from another subtitle file or a video's track
                                  (none: it fails)
  "hold": [tools]                 a run of one of these stands still until FOLDER/go-TOOL is there

Nothing here waits by the clock: a held run says it's there (FOLDER/held-TOOL) and goes on when
the test says so. Standard library only, run with -I -S."""
import json
import os
import sys
import time

VIDEO = {"format": {"duration": "600.0", "format_name": "mov,mp4,m4a,3gp,3g2,mj2"},
         "streams": [{"index": 0, "codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p", "width": 1280,
                      "height": 720, "avg_frame_rate": "25/1", "r_frame_rate": "25/1", "disposition": {"default": 1}},
                     {"index": 1, "codec_type": "audio", "codec_name": "aac", "avg_frame_rate": "0/0",
                      "r_frame_rate": "0/0", "disposition": {"default": 1}}]}
STREAM_BYTES = 200_000


def stream_bytes(n):
    """What ffmpeg "converts" a video to: n bytes, different at every place in the stream."""
    return b"".join(b"%015d\n" % i for i in range(0, n + 16, 16))[:n]


def main(folder, tool, args):
    run = {"tool": tool, "args": args}
    if tool == "yt-dlp":
        run["stdin"] = sys.stdin.read()
    run["pid"] = os.getpid()
    with open(os.path.join(folder, "runs"), "a", encoding="utf-8") as f:
        f.write(json.dumps(run) + "\n")
    try:
        with open(os.path.join(folder, "plan.json"), encoding="utf-8") as f:
            plan = json.load(f)
    except FileNotFoundError:
        plan = {}

    def fail(text):
        sys.stderr.write(text + "\n")
        sys.exit(1)

    if tool in plan.get("hold", []):
        open(os.path.join(folder, f"held-{tool}"), "w").close()
        while not os.path.exists(os.path.join(folder, f"go-{tool}")):
            if not os.path.isdir(folder):   # the test is over
                sys.exit(1)
            time.sleep(0.01)

    if tool == "ffprobe":
        answer = plan.get("probe", {}).get(os.path.basename(args[-1]), VIDEO)
        if "fails" in answer:
            fail(answer["fails"])
        print(json.dumps(answer))
    elif tool == "yt-dlp":
        answer = plan.get("link") or {"fails": "ERROR: no plan for this link"}
        if "fails" in answer:
            fail(answer["fails"])
        print(json.dumps(answer))
    elif args[-1] == "pipe:1":
        st = plan.get("stream", {})
        if set(st.get("fails", [])) & set(args):
            fail("the encoder said no")
        out = sys.stdout.buffer
        out.write(stream_bytes(st.get("bytes", STREAM_BYTES)))
        out.flush()
        while st.get("hold") and os.path.isdir(folder):   # until it's killed
            time.sleep(0.01)
    elif args[-2:] == ["null", "-"]:   # a hardware encoder's trial
        if args[args.index("-c:v") + 1] not in plan.get("encoders", []):
            fail("no such encoder here")
    else:   # a subtitle file, or a video's text track, made into an .srt
        if not plan.get("subs"):
            fail("no subtitles")
        with open(args[-1], "w", encoding="utf-8") as f:
            f.write(plan["subs"])


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2], sys.argv[3:])
