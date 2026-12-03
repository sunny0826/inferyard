import XCTest

@MainActor
extension EnginesRealUITests {
    func chooseMenuOption(menuLabel: String, exactItem: String, timeout: TimeInterval) {
        let menu = app.menuButtons[menuLabel].firstMatch
        wait("Menu \(menuLabel) exists and is enabled", timeout: timeout) {
            menu.exists && menu.isEnabled
        }
        revealIfNeeded(menu)
        if !menu.isHittable {
            dismissFloatingNotificationsIfPresent()
        }
        menu.click()
        let item = app.menuItems[exactItem].firstMatch
        expectExists(item, timeout: 10)
        item.click()
    }

    func chooseMenuPrefixOption(
        menuLabel: String,
        prefix: String,
        excluding: String?,
        timeout: TimeInterval
    ) {
        let menu = app.menuButtons[menuLabel].firstMatch
        wait("Menu \(menuLabel) exists and is enabled", timeout: timeout) {
            menu.exists && menu.isEnabled
        }
        revealIfNeeded(menu)
        if !menu.isHittable {
            dismissFloatingNotificationsIfPresent()
        }
        menu.click()
        let matchFmt = "(title BEGINSWITH %@ OR (title BEGINSWITH '[' AND title CONTAINS %@))"
        let pred: NSPredicate
        if let excluding, !excluding.isEmpty {
            pred = NSPredicate(format: "\(matchFmt) AND title != %@ AND NOT (title ENDSWITH %@)", prefix, "] " + prefix, excluding, "] " + excluding)
        } else {
            pred = NSPredicate(format: matchFmt, prefix, "] " + prefix)
        }
        let item = app.menuItems.matching(pred).firstMatch
        expectExists(item, timeout: 10)
        item.click()
    }

    func buttonMatching(_ label: String) -> XCUIElement {
        app.buttons.matching(NSPredicate(format: "title == %@ OR label == %@", label, label)).firstMatch
    }

    func dismissFloatingNotificationsIfPresent() {
        let dismissPred = NSPredicate(
            format: "title BEGINSWITH %@ OR label BEGINSWITH %@", "关闭通知：", "关闭通知："
        )
        for _ in 0..<4 {
            let dismissBtn = app.buttons.matching(dismissPred).firstMatch
            guard dismissBtn.exists && dismissBtn.isHittable else { break }
            dismissBtn.click()
        }
    }

    func closeDrawer(closeLabel: String, markerText: String) {
        let closeBtn = buttonMatching(closeLabel)
        if closeBtn.exists && closeBtn.isHittable {
            closeBtn.click()
        } else {
            app.typeKey(.escape, modifierFlags: [])
        }
        wait("Drawer closes (\(markerText))", timeout: 10) {
            !self.textExists(markerText)
        }
    }

    func revealIfNeeded(_ element: XCUIElement) {
        let scroll = mainWindow.children(matching: .scrollView).element(boundBy: 1)
        guard scroll.exists else { return }
        for _ in 0..<6 {
            let viewport = scroll.frame
            let frame = element.frame
            if frame.isEmpty || viewport.isEmpty { return }
            if frame.minY >= viewport.minY && frame.maxY <= viewport.maxY {
                return
            }
            let delta = frame.maxY > viewport.maxY ? viewport.maxY - frame.maxY : viewport.minY - frame.minY
            scroll.scroll(byDeltaX: 0, deltaY: delta.rounded(.awayFromZero))
        }
    }

    func click(_ label: String, timeout: TimeInterval = 15) {
        let button = buttonMatching(label)
        wait("Button \(label) exists, is enabled, and becomes hittable", timeout: timeout) {
            guard button.exists && button.isEnabled else { return false }
            self.revealIfNeeded(button)
            if button.isHittable { return true }
            self.dismissFloatingNotificationsIfPresent()
            return button.isHittable
        }
        button.click()
    }

    func clickSectionSwitch(_ name: String, timeout: TimeInterval = 10) {
        let titleOrLabel = NSPredicate(format: "title == %@ OR label == %@", name, name)
        let textPred = NSPredicate(format: "label == %@ OR value == %@", name, name)
        let candidates = [
            app.tabs.matching(titleOrLabel).firstMatch,
            app.buttons.matching(titleOrLabel).firstMatch,
            app.radioButtons.matching(titleOrLabel).firstMatch,
            app.otherElements.matching(titleOrLabel).firstMatch,
            app.staticTexts.matching(textPred).firstMatch,
        ]
        var target = candidates[0]
        wait("Section switch \(name) exists", timeout: timeout) {
            for candidate in candidates where candidate.exists {
                self.revealIfNeeded(candidate)
                if !candidate.isHittable { self.dismissFloatingNotificationsIfPresent() }
                if candidate.isHittable { target = candidate; return true }
            }
            return false
        }
        target.click()
    }

    func textExists(_ value: String) -> Bool {
        app.descendants(matching: .any)
            .matching(NSPredicate(format: "label == %@ OR value == %@", value, value)).firstMatch.exists
    }

    func anyTextContains(_ substring: String) -> Bool {
        app.descendants(matching: .any)
            .matching(NSPredicate(format: "label CONTAINS[c] %@ OR title CONTAINS[c] %@", substring, substring))
            .firstMatch.exists
    }

    func expectText(_ value: String, timeout: TimeInterval = 10) {
        wait("Missing text: \(value)", timeout: timeout) { self.textExists(value) }
    }

    func expectInstalledModelCard(title: String, format: String, timeout: TimeInterval = 10) {
        let card = app.groups.matching(NSPredicate(format: "label == %@ OR title == %@", title, title)).firstMatch
        let titleEl = card.staticTexts.matching(NSPredicate(format: "label == %@ OR value == %@", title, title)).firstMatch
        let formatEl = card.staticTexts.matching(NSPredicate(format: "label == %@ OR value == %@", format, format)).firstMatch
        wait("Missing installed model card: \(title) (\(format))", timeout: timeout) {
            card.exists && titleEl.exists && formatEl.exists
        }
    }

    func expectExists(_ element: XCUIElement, timeout: TimeInterval) {
        wait("Element must exist: \(element)", timeout: timeout) { element.exists }
    }

    func wait(_ description: String, timeout: TimeInterval, condition: @escaping () -> Bool) {
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        while true {
            if condition() { return }
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            if remaining <= 0 { XCTFail(description); return }
            RunLoop.current.run(until: Date().addingTimeInterval(min(0.2, remaining)))
        }
    }

    func keepScreenshot(_ name: String) {
        guard mainWindow.exists else { return }
        let attachment = XCTAttachment(screenshot: mainWindow.screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
