package atvremote

// The messages the simulator sends and reads, from polo.proto (pairing) and
// remotemessage.proto (the remote), as androidtvremote2 0.3.3 ships them. Only the fields a
// TV and Beam use are here.

// Pairing: OuterMessage and what it carries (polo.proto, proto2).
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

	statusOK        = 200
	statusError     = 400
	statusBadSecret = 402

	encodingHex = 3
	roleInput   = 1
)

// Remote: RemoteMessage's fields (remotemessage.proto, proto3).
const (
	rmConfigure     = 1
	rmSetActive     = 2
	rmError         = 3
	rmPingRequest   = 8
	rmPingResponse  = 9
	rmKeyInject     = 10
	rmImeKeyInject  = 20
	rmImeBatchEdit  = 21
	rmImeShow       = 22
	rmStart         = 40
	rmSetVolume     = 50
	rmAppLinkLaunch = 90
)

// Android key codes (RemoteKeyCode) the simulator acts on.
const (
	keyVolumeUp   = 24
	keyVolumeDown = 25
	keyPower      = 26
	keyVolumeMute = 164
)

// Feature bits (androidtvremote2's Feature): what a TV says it supports in remote_configure.
const (
	featurePing    = 1 << 0
	featureKey     = 1 << 1
	featureIME     = 1 << 2
	featureVoice   = 1 << 3
	featureUnknown = 1 << 4
	featurePower   = 1 << 5
	featureVolume  = 1 << 6
	featureAppLink = 1 << 9

	// What a Google TV says it has: everything androidtvremote2 knows of
	defaultFeatures = featurePing | featureKey | featureIME | featureVoice | featureUnknown | featurePower |
		featureVolume | featureAppLink
)

// outer wraps a pairing message: protocol version 2 and a status.
func outer(status int, num int, inner enc) []byte {
	e := enc(nil).varint2(poloProtocolVersion, 2).varint2(poloStatus, uint64(status))
	if num != 0 {
		e = e.bytes(num, inner)
	}
	return e
}

func pairingAck(serverName string) []byte {
	return outer(statusOK, poloPairingAck, enc(nil).bytes(1, []byte(serverName)))
}

// serverOptions: the TV's own options, a 6-digit hexadecimal code it shows.
func serverOptions() []byte {
	encoding := enc(nil).varint2(1, encodingHex).varint2(2, 6)
	return outer(statusOK, poloOptions, enc(nil).bytes(2, encoding).varint2(3, roleInput))
}

func configurationAck() []byte { return outer(statusOK, poloConfigAck, nil) }

func secretAck(secret []byte) []byte {
	return outer(statusOK, poloSecretAck, enc(nil).bytes(1, secret))
}

func poloFailure(status int) []byte { return outer(status, 0, nil) }

func remote(num int, inner enc) []byte { return enc(nil).bytes(num, inner) }

func remoteConfigure(features int, vendor, model string) []byte {
	info := enc(nil).str(1, model).str(2, vendor).varint(3, 1).str(4, "1").
		str(5, "com.google.android.tv.remote.service").str(6, "5.2.473254133")
	return remote(rmConfigure, enc(nil).varint(1, uint64(features)).bytes(2, info))
}

func remoteSetActive(features int) []byte {
	return remote(rmSetActive, enc(nil).varint(1, uint64(features)))
}

func remoteStart(on bool) []byte { return remote(rmStart, enc(nil).boolean(1, on)) }

// imeKeyInject: the app in front, and the text field with focus (field 0: none).
func imeKeyInject(app string, counter, field int) []byte {
	info := enc(nil).varint(1, uint64(counter)).str(12, app)
	e := enc(nil).bytes(1, info)
	if field != 0 {
		e = e.bytes(2, enc(nil).varint(1, uint64(field)))
	}
	return remote(rmImeKeyInject, e)
}

// imeShow: the TV's keyboard is up for the field numbered field.
func imeShow(field int) []byte {
	return remote(rmImeShow, enc(nil).bytes(2, enc(nil).varint(1, uint64(field))))
}

func setVolume(level, max int, muted bool) []byte {
	return remote(rmSetVolume, enc(nil).varint(6, uint64(max)).varint(7, uint64(level)).boolean(8, muted))
}

func pingRequest(val int) []byte {
	return remote(rmPingRequest, enc(nil).varint(1, uint64(val)))
}

// linkRefused: the remote_error a TV sends for a link it can't open, the request it refused
// inside it, as the remote service echoes it back.
func linkRefused(link string) []byte {
	return refusal(remote(rmAppLinkLaunch, enc(nil).str(1, link)))
}

// refusal: the remote_error for a request the TV refused, the request (a RemoteMessage)
// echoed inside it.
func refusal(request []byte) []byte {
	return remote(rmError, enc(nil).boolean(1, true).bytes(2, request))
}
