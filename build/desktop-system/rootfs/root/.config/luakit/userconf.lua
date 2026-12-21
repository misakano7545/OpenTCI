-- OpenTCI terminal kiosk: no tab/status chrome, always fullscreen.
local window = require("window")
window.add_signal("init", function (w)
    w.tabs.show_tabs = false
    w.win.fullscreen = true
end)
