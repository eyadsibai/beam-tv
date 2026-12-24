# Offline demo sample

`sample.mp4` is a 20-second synthetic color bar and tone clip generated with FFmpeg's `smptebars` and `sine` filters. It contains no downloaded video, sound or third-party recording. The generated sample is distributed under the repository's [MIT license](../../../LICENSE).

Generate it offline from this directory with:

```sh
ffmpeg -nostdin -filter_threads 1 -f lavfi -i 'smptebars=size=320x180:rate=24' \
  -f lavfi -i 'sine=frequency=440:sample_rate=44100' -t 20 \
  -c:v libx264 -threads 2 -pix_fmt yuv420p -profile:v baseline -level 3.0 -crf 30 \
  -c:a aac -b:a 32k -movflags +faststart -metadata title='Beam demo' sample.mp4
```

The H.264 baseline video and AAC audio in an MP4 container are suitable for the direct-play casting demo.
