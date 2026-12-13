package remotev2

import (
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/shared/pbwire"
)

// The fields used here of polo.proto (pairing, proto2) and remotemessage.proto (the
// remote, proto3), as androidtvremote2 0.3.3 has them. Fields are written in the order
// the protos number them, as protobuf's own encoders do, so the bytes are the library's:
// tests/fixtures/atvremote holds what it sends.

// OuterMessage (polo.proto)
const (
	poloProtocolVersion = 1
	poloStatus          = 2
	poloPairingRequest  = 10
	poloPairingAck      = 11
	poloOptions         = 20
	poloConfiguration   = 30
	poloConfigAck       = 31
	poloSecret          = 40
	poloSecretAck       = 41
)

// Status values of OuterMessage.
const (
	StatusOK        = 200
	StatusFailed    = 400
	StatusBadConfig = 401
	StatusBadSecret = 402
)

// Options and Configuration (polo.proto)
const (
	optionsInputEncodings = 1
	optionsPreferredRole  = 3
	encodingType          = 1
	encodingSymbolLength  = 2
	configurationEncoding = 1
	configurationRole     = 2

	encodingHexadecimal = 3
	roleInput           = 1
	codeLength          = 6 // symbols in the code the TV shows
)

// RemoteMessage (remotemessage.proto)
const (
	rmConfigure      = 1
	rmSetActive      = 2
	rmError          = 3
	rmPingRequest    = 8
	rmPingResponse   = 9
	rmKeyInject      = 10
	rmImeKeyInject   = 20
	rmImeBatchEdit   = 21
	rmImeShowRequest = 22
	rmStart          = 40
	rmSetVolumeLevel = 50
	rmAppLinkLaunch  = 90
)

// remoteFieldNames names RemoteMessage's fields, for a remote_error: which request the TV
// refused is said by its field's name, never by what was in it (a link with a token, or
// what was typed).
var remoteFieldNames = map[int]string{
	1: "remote_configure", 2: "remote_set_active", 3: "remote_error", 8: "remote_ping_request",
	9: "remote_ping_response", 10: "remote_key_inject", 20: "remote_ime_key_inject",
	21: "remote_ime_batch_edit", 22: "remote_ime_show_request", 30: "remote_voice_begin",
	31: "remote_voice_payload", 32: "remote_voice_end", 40: "remote_start", 50: "remote_set_volume_level",
	51: "remote_adjust_volume_level", 60: "remote_set_preferred_audio_device",
	61: "remote_reset_preferred_audio_device", 90: "remote_app_link_launch_request",
}

// Features (RemoteConfigure.code1 and RemoteSetActive.active): what each side does.
const (
	FeaturePing    = 1 << 0
	FeatureKey     = 1 << 1
	FeatureIME     = 1 << 2
	FeatureVoice   = 1 << 3
	FeaturePower   = 1 << 5
	FeatureVolume  = 1 << 6
	FeatureAppLink = 1 << 9

	// ClientFeatures is what this client asks for: androidtvremote2's set with the IME on
	// and voice off, as the Python androidtv runs it (615).
	ClientFeatures = FeaturePing | FeatureKey | FeaturePower | FeatureVolume | FeatureAppLink | FeatureIME
)

// ---------- pairing ----------

// outer is an OuterMessage with protocol version 2 and status OK, and one field: the step.
func outer(field int, step []byte) []byte {
	b := pbwire.AppendUint(nil, poloProtocolVersion, 2)
	b = pbwire.AppendUint(b, poloStatus, StatusOK)
	return pbwire.AppendBytes(b, field, step)
}

func pairingRequest(clientName string) []byte {
	b := pbwire.AppendString(nil, 1, "atvremote") // service_name
	b = pbwire.AppendString(b, 2, clientName)     // client_name
	return outer(poloPairingRequest, b)
}

func hexEncoding() []byte {
	b := pbwire.AppendUint(nil, encodingType, encodingHexadecimal)
	return pbwire.AppendUint(b, encodingSymbolLength, codeLength)
}

func options() []byte {
	b := pbwire.AppendBytes(nil, optionsInputEncodings, hexEncoding())
	b = pbwire.AppendUint(b, optionsPreferredRole, roleInput)
	return outer(poloOptions, b)
}

func configuration() []byte {
	b := pbwire.AppendBytes(nil, configurationEncoding, hexEncoding())
	b = pbwire.AppendUint(b, configurationRole, roleInput)
	return outer(poloConfiguration, b)
}

func secretMessage(secret []byte) []byte {
	return outer(poloSecret, pbwire.AppendBytes(nil, 1, secret))
}

// ---------- the remote ----------

func remote(field int, body []byte) []byte { return pbwire.AppendBytes(nil, field, body) }

// configureReply answers the TV's remote_configure: the features both sides have, and
// the device info androidtvremote2 gives.
func configureReply(features int) []byte {
	info := pbwire.AppendUint3(nil, 3, 1)             // unknown1
	info = pbwire.AppendString3(info, 4, "1")         // unknown2
	info = pbwire.AppendString3(info, 5, "atvremote") // package_name
	info = pbwire.AppendString3(info, 6, "1.0.0")     // app_version
	b := pbwire.AppendInt3(nil, 1, int64(features))   // code1
	b = pbwire.AppendBytes(b, 2, info)                // device_info
	return remote(rmConfigure, b)
}

func setActiveReply(features int) []byte {
	return remote(rmSetActive, pbwire.AppendInt3(nil, 1, int64(features)))
}

func pingResponse(val1 int32) []byte {
	return remote(rmPingResponse, pbwire.AppendInt3(nil, 1, int64(val1)))
}

func keyInject(code KeyCode, dir Direction) []byte {
	b := pbwire.AppendInt3(nil, 1, int64(code))
	b = pbwire.AppendInt3(b, 2, int64(dir))
	return remote(rmKeyInject, b)
}

func appLinkLaunch(link string) []byte {
	return remote(rmAppLinkLaunch, pbwire.AppendString3(nil, 1, link))
}

// imeBatchEdit puts text in the focused field with the cursor after it. Its start and end
// count code points, as Python's len does.
func imeBatchEdit(imeCounter, fieldCounter int32, text string) []byte {
	n := int64(utf8.RuneCountInString(text))
	obj := pbwire.AppendInt3(nil, 1, n)      // start
	obj = pbwire.AppendInt3(obj, 2, n)       // end
	obj = pbwire.AppendString3(obj, 3, text) // value
	edit := pbwire.AppendInt3(nil, 1, 1)     // insert
	edit = pbwire.AppendBytes(edit, 2, obj)  // text_field_status
	b := pbwire.AppendInt3(nil, 1, int64(imeCounter))
	b = pbwire.AppendInt3(b, 2, int64(fieldCounter))
	b = pbwire.AppendBytes(b, 3, edit) // edit_info (repeated: the one)
	return remote(rmImeBatchEdit, b)
}
