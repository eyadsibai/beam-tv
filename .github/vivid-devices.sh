#!/usr/bin/env bash
# CI-only metadata guard. This never opens a CEC or video character device.
set -euo pipefail
shopt -s nullglob

die() { echo "vivid setup: $*" >&2; exit 1; }
platform=/sys/devices/platform/vivid.0
driver=/sys/bus/platform/drivers/vivid

identity() {
  local path=$1 node=$2 mode token _fs _inode major minor number char_link metadata
  # GNU stat does not follow a symlink without -L. Check the raw file type
  # and keep the dev/inode identity as well as the character major/minor.
  metadata=$(stat -c '%f %d:%i:%t:%T' -- "$path") || die "cannot stat $path"
  read -r mode token <<< "$metadata"
  (( (16#$mode & 0170000) == 0020000 )) || die "$path is not a character device"
  IFS=: read -r _fs _inode major minor <<< "$token"
  printf -v number '%d:%d' "0x$major" "0x$minor"
  [[ $(<"$node/dev") == "$number" ]] || die "$path device number differs from sysfs"
  char_link=$(readlink -e "/sys/dev/char/$number") || die "$path has no sysfs character link"
  [[ $char_link == "$node" ]] || die "$path character link differs from its bus device"
  printf '%s=%s' "$path" "$token"
}

case ${1:-} in
  cec)
    adapters=(/dev/cec*)
    bus=(/sys/bus/cec/devices/*)
    other=(/dev/ttyACM* /dev/ttyUSB* /dev/hidraw* /sys/bus/usb/devices/[0-9]*-[1-9]*)
    (( ${#other[@]} == 0 )) || die "other hardware adapters visible; refusing enumeration"
    (( ${#adapters[@]} == 2 && ${#bus[@]} == 2 )) || die "expected exactly two vivid CEC adapters"
    pins=()
    for path in "${adapters[@]}"; do
      name=${path##*/}
      [[ $name =~ ^cec(0|[1-9][0-9]*)$ ]] || die "unexpected CEC device name"
      node=$(readlink -e "/sys/bus/cec/devices/$name") || die "$path has no CEC bus device"
      [[ $node == "$platform/$name" ]] || die "$path is not a vivid platform device"
      actual_driver=$(readlink -e "${node%/*}/driver") || die "$path has no platform driver"
      [[ $actual_driver == "$driver" ]] || die "refusing a non-vivid CEC adapter"
      pins+=("$(identity "$path" "$node")") || exit 1
    done
    printf '%s\n' "${pins[*]}"
    ;;
  video)
    entry=/sys/class/video4linux/video0
    node=$(readlink -e "$entry") || die "video0 has no video class device"
    parent=$(readlink -e "$entry/device") || die "video0 has no platform parent"
    actual_driver=$(readlink -e "$entry/device/driver") || die "video0 has no platform driver"
    [[ $parent == "$platform" && $node == "$platform/video4linux/video0" && $actual_driver == "$driver" ]] || die "refusing a non-vivid video device"
    identity /dev/video0 "$node" >/dev/null
    ;;
  *) die "expected cec or video" ;;
esac
