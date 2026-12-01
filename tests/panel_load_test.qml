import QtQuick
import Quickshell
import qs.Ui
import "omixoro/widget" as Omixoro

// Loads the panel on the shell it is staged with and shows every view, for
// panel_state_test.sh to fail on any QML warning the widget raises there.
ShellRoot {
  PluginBarApi { id: bar; pluginId: "dev.readeem.omixoro" }

  FloatingWindow {
    implicitWidth: 422
    implicitHeight: 722
    Omixoro.Panel {
      id: panel
      width: 420
      height: 720
      bar: bar
      Component.onCompleted: open()
    }
  }

  StateTest {
    name: "PANEL"
    steps: ["configs", "subs", "rules", "conns", "settings"].map(function(view, i) {
      return { name: view, until: function() { return panel.service.proxiesLoaded }, then: function() { panel.view = view } }
    }).concat([{ then: function() { panel.close() } }])
  }
}
