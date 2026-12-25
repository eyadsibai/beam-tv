import QtQuick

// A small bold label that opens a section ("Now playing", "Queue")
Text {
  id: root

  property color foreground: Style.foreground
  property string fontFamily: Style.font.family
  property real fontSize: Style.font.caption

  // Callers bind `text`, which may hold a file's or a TV's name: never rich text
  textFormat: Text.PlainText
  color: Style.quietFor(foreground, 1.4)
  font.family: fontFamily
  font.pixelSize: fontSize
  font.bold: true
  // Room for glyphs that paint above the line box, so a clipping list doesn't cut them
  topPadding: Math.ceil(fontSize * 0.15)
}
