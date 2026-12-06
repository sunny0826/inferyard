import XCTest

@MainActor
extension PreviewUITests {
    func selectScene(_ label: String) {
        let trigger = app.popUpButtons["模拟场景"]
        if currentScene == label && trigger.exists && String(describing: trigger.value ?? "") == label {
            click("重置场景")
            return
        }
        let list = app.scrollViews["模拟场景列表"]
        for attempt in 0..<3 {
            if !list.exists {
                trigger.click()
            }
            expectExists(list, timeout: 5)
            // Wait for the menu's 360ms bounce entrance to settle before measuring option frames.
            RunLoop.current.run(until: Date().addingTimeInterval(0.4))
            let option = list.staticTexts[label].firstMatch
            var clicked = false
            for _ in 0..<16 {
                let viewport = list.frame.insetBy(dx: 0, dy: 4)
                let frame = option.frame
                if !frame.isEmpty && viewport.contains(frame) {
                    // Move the pointer inside the list first so crossing a half-clipped edge item
                    // finishes MyGo SelectBase's hover ScrollIntoView before clicking the target row.
                    option.hover()
                    RunLoop.current.run(until: Date().addingTimeInterval(0.08))
                    let settledViewport = list.frame.insetBy(dx: 0, dy: 4)
                    let settledFrame = option.frame
                    if !settledFrame.isEmpty && settledViewport.contains(settledFrame) {
                        option.click()
                        wait("scene selector closes", timeout: 3) { !list.exists }
                        clicked = true
                        break
                    }
                }
                let refViewport = list.frame
                let refFrame = option.frame
                list.scroll(byDeltaX: 0, deltaY: refFrame.midY < refViewport.midY ? refViewport.height / 2 : -refViewport.height / 2)
            }
            if clicked {
                let deadline = ProcessInfo.processInfo.systemUptime + 2
                while ProcessInfo.processInfo.systemUptime < deadline {
                    if (app.dialogs.firstMatch.exists && !trigger.exists)
                        || (trigger.exists && String(describing: trigger.value ?? "") == label) {
                        currentScene = label
                        return
                    }
                    RunLoop.current.run(until: Date().addingTimeInterval(0.05))
                }
            }
            if attempt == 2 {
                let currentVal = trigger.exists ? String(describing: trigger.value) : "<modal-obscured>"
                XCTFail("Scene option could not be selected: \(label), current: \(currentVal), option: \(option.frame), list: \(list.frame)")
            }
        }
    }

    var contentScrollView: XCUIElement {
        let scrollViews = app.windows["InferYard Studio · UI 调试"].children(matching: .scrollView)
        let candidates = scrollViews.allElementsBoundByIndex.filter { $0.exists && !$0.frame.isEmpty }
        return candidates.max(by: { $0.frame.width < $1.frame.width }) ?? scrollViews.firstMatch
    }

    func revealInContent(_ element: XCUIElement) {
        let content = contentScrollView
        for _ in 0..<8 {
            let viewport = content.frame
            let frame = element.frame
            if !frame.isEmpty && viewport.contains(frame) { return }
            let delta = frame.maxY > viewport.maxY ? viewport.maxY - frame.maxY - 24 : viewport.minY - frame.minY + 24
            content.scroll(byDeltaX: 0, deltaY: delta.rounded(.awayFromZero))
        }
        XCTAssertTrue(element.isHittable, "The control must be operable after scrolling")
    }

    /// expandFold opens a disclosure that is part of the page rather than a
    /// card, such as the resource sample table.
    func expandFold(_ label: String) {
        let triangle = app.disclosureTriangles[label]
        if triangle.exists {
            revealInContent(triangle)
            triangle.click()
            return
        }
        click(label)
    }

    func keepScreenshot(_ name: String) {
        let attachment = XCTAttachment(screenshot: app.windows["InferYard Studio · UI 调试"].screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }

    /// expectBundleLabels checks the labeled evaluation-set group and each
    /// set's description.
    func expectBundleLabels() {
        expectText("测评题集")
        expectText("· 中文综合能力")
        expectText("· SVG 动画绘图测评题集")
    }

    /// prepareSpeed chooses the specialty benchmark, a segmented switch that
    /// stays one click away instead of a dropdown.
    func prepareSpeed() {
        selectTab("长上下文速度")
        expectText("zh-context-speed · 5 次测量 · 每次输出 256 token")
    }

    /// expectFirstUseGuide checks the preparation card's milestones and its
    /// settings shortcut.
    func expectFirstUseGuide() {
        expectText("首次使用流程：1. 准备运行环境 → 2. 获取引擎与模型 → 3. 开始首次测评")
        expectExists(app.buttons["前往设置"], timeout: 5)
    }

    func prepare() {
        click("准备环境")
        let engineTrigger = app.popUpButtons["引擎"].firstMatch
        wait("engine becomes selectable", timeout: 10) {
            engineTrigger.exists && engineTrigger.isEnabled
        }
        let modelTrigger = app.popUpButtons["测评模型"].firstMatch
        expectExists(modelTrigger, timeout: 5)
        XCTAssertFalse(modelTrigger.isEnabled, "Model dropdown must stay disabled until an engine is selected")
        chooseEngine("preview-engine · llama-server")
        chooseModel("Preview-Model-Q4.gguf · GGUF")
        wait("benchmark becomes available", timeout: 10) {
            self.app.buttons["开始测评"].exists && self.app.buttons["开始测评"].isEnabled
        }
    }

    private func chooseRichSelectOption(fieldLabel: String, optionLabel: String, closeDescription: String) {
        let trigger = app.popUpButtons[fieldLabel].firstMatch
        expectExists(trigger, timeout: 10)
        revealInContent(trigger)
        let list = app.scrollViews[fieldLabel].firstMatch
        if !list.exists {
            trigger.click()
        }
        expectExists(list, timeout: 5)
        RunLoop.current.run(until: Date().addingTimeInterval(0.35))
        let displayLabel: String = {
            guard optionLabel.hasPrefix("["), let closeRange = optionLabel.range(of: "] ") else {
                return optionLabel
            }
            return String(optionLabel[closeRange.upperBound...])
        }()
        let rowItem = list.tableRows.matching(
            NSPredicate(format: "label == %@ OR title == %@", optionLabel, optionLabel)
        ).firstMatch
        let textItem = list.staticTexts.matching(
            NSPredicate(format: "label == %@ OR value == %@", displayLabel, displayLabel)
        ).firstMatch
        var item = rowItem
        wait("rich select option \(optionLabel) exists", timeout: 5) {
            if rowItem.exists {
                item = rowItem
                return true
            }
            if textItem.exists {
                item = textItem
                return true
            }
            return false
        }
        for _ in 0..<12 {
            let viewport = list.frame
            let frame = item.frame
            if !frame.isEmpty && !viewport.isEmpty && frame.minY >= viewport.minY - 1 && frame.maxY <= viewport.maxY + 1 {
                item.hover()
                RunLoop.current.run(until: Date().addingTimeInterval(0.05))
                let settledViewport = list.frame
                let settledFrame = item.frame
                if !settledFrame.isEmpty && settledFrame.minY >= settledViewport.minY - 1 && settledFrame.maxY <= settledViewport.maxY + 1 {
                    break
                }
            }
            if frame.isEmpty || viewport.isEmpty { break }
            list.scroll(byDeltaX: 0, deltaY: frame.midY < viewport.midY ? viewport.height / 2 : -viewport.height / 2)
        }
        item.click()
        wait(closeDescription, timeout: 5) { !list.exists }
        wait("\(fieldLabel) reflects selected value \(optionLabel)", timeout: 5) {
            trigger.exists && String(describing: trigger.value ?? "") == optionLabel
        }
    }

    /// chooseEngine picks one entry from the task page's 引擎 dropdown, which
    /// unlocks and filters 测评模型 to compatible models.
    func chooseEngine(_ label: String) {
        chooseRichSelectOption(fieldLabel: "引擎", optionLabel: label, closeDescription: "engine selection closes")
    }

    /// chooseModel picks one entry from the task page's 测评模型 dropdown.
    /// Requires a usable engine to be selected first.
    func chooseModel(_ label: String) {
        chooseRichSelectOption(fieldLabel: "测评模型", optionLabel: label, closeDescription: "model selection closes")
    }

    func openMenu(_ label: String) {
        let button = app.popUpButtons[label].firstMatch
        wait("popup button \(label) is enabled", timeout: 5) { button.exists && button.isEnabled }
        button.click()
    }

    /// poll waits for a condition without failing the test when it times out,
    /// so callers can probe an optional state and then recover from it. `wait`
    /// fails the test on timeout and must stay reserved for hard assertions.
    @discardableResult
    func poll(timeout: TimeInterval, condition: () -> Bool) -> Bool {
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        while true {
            if condition() { return true }
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            if remaining <= 0 { return false }
            RunLoop.current.run(until: Date().addingTimeInterval(min(0.1, remaining)))
        }
    }

    /// dismissSystemNotificationIfNeeded clears a foreground macOS system
    /// dialog and hands focus back to the app under test. On CI runners
    /// `com.apple.UserNotificationCenter` can present a dialog in the middle of
    /// the screen, which swallows the next synthesized click, so a click that
    /// was delivered to the app can silently do nothing.
    ///
    /// The dialog's buttons expose identifiers such as `action-button-3` rather
    /// than their localized titles, so identifiers are matched first and the
    /// localized titles follow. Returns whether a system dialog was found, so
    /// callers can log the retry.
    @discardableResult
    func dismissSystemNotificationIfNeeded() -> Bool {
        let center = XCUIApplication(bundleIdentifier: "com.apple.UserNotificationCenter")
        let dialog = center.dialogs.firstMatch
        let alert = center.alerts.firstMatch
        guard dialog.exists || alert.exists else { return false }
        let scopes = [dialog, alert, center]
        let names = [
            "action-button-3", "action-button-2", "不允许", "Don’t Allow", "Don't Allow",
            "关闭", "取消", "稍后", "Close", "Cancel", "Later", "Not Now", "好", "OK",
            "action-button-1",
        ]
        var clicked = false
        for name in names where !clicked {
            for scope in scopes {
                let candidate = scope.buttons[name].firstMatch
                if candidate.exists && candidate.isHittable {
                    candidate.click()
                    clicked = true
                    break
                }
            }
        }
        if !clicked {
            let fallback = (dialog.exists ? dialog : alert).buttons.firstMatch
            if fallback.exists && fallback.isHittable {
                fallback.click()
                clicked = true
            }
        }
        if clicked {
            poll(timeout: 2.0) { !dialog.exists && !alert.exists }
        }
        app.activate()
        return true
    }

    func click(_ label: String, timeout: TimeInterval = 5) {
        let content = contentScrollView
        let contentButton = content.buttons[label].firstMatch
        let button = contentButton.exists ? contentButton : app.buttons[label].firstMatch
        wait("button \(label) is enabled", timeout: timeout) {
            button.exists && button.isEnabled && (contentButton.exists || button.isHittable)
        }
        if contentButton.exists {
            revealInContent(button)
        }
        button.click()
    }

    /// selectTab chooses a page tab. MyGo exports RoleTab as an AXTabButton, so
    /// macOS reports a `Tab` element whose name is its title, not a button or a
    /// radio button. Callers assert the chosen tab's content, which proves the
    /// choice took effect.
    func selectTab(_ name: String, timeout: TimeInterval = 5) {
        let tab = waitForTab(name, timeout: timeout)
        if !tab.isHittable {
            revealInContent(tab)
        }
        wait("Tab \(name) is hittable", timeout: timeout) { tab.exists && tab.isHittable }
        tab.click()
    }

    /// expectTab waits for a page tab, which expectText cannot find because a
    /// tab's name is its title and its value is only the chosen flag.
    func expectTab(_ name: String, timeout: TimeInterval = 5) {
        _ = waitForTab(name, timeout: timeout)
    }

    /// waitForTab polls both tab roles until one appears and returns it. A tab
    /// can render a few frames after its page data loads, so choosing a query
    /// once would watch the wrong one and time out even after the tab arrived;
    /// a host may also export the same tab as a radio button.
    @discardableResult
    func waitForTab(_ name: String, timeout: TimeInterval) -> XCUIElement {
        let predicate = NSPredicate(format: "title == %@ OR label == %@", name, name)
        let tabElement = app.tabs.matching(predicate).firstMatch
        let radioElement = app.radioButtons.matching(predicate).firstMatch
        var found = tabElement
        wait("Missing tab: \(name)", timeout: timeout) {
            if tabElement.exists {
                found = tabElement
                return true
            }
            if radioElement.exists {
                found = radioElement
                return true
            }
            return false
        }
        return found
    }

    func expectText(_ text: String, timeout: TimeInterval = 10) {
        let element = self.text(text)
        wait("Missing text: \(text)", timeout: timeout) { element.exists }
    }

    func textContaining(_ substring: String) -> XCUIElement {
        app.descendants(matching: .any).matching(
            NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", substring, substring)
        ).firstMatch
    }

    func expectTextContaining(_ substring: String, timeout: TimeInterval = 10) {
        let element = textContaining(substring)
        wait("Missing text containing: \(substring)", timeout: timeout) { element.exists }
    }

    /// selectSegment clicks a segmented control option (exposed by MyGo as AXRadioButton, AXTab, or AXButton).
    @discardableResult
    func selectSegment(_ name: String, in scope: XCUIElement? = nil, reveal: Bool = false, timeout: TimeInterval = 5) -> XCUIElement {
        let root = scope ?? app!
        let predicate = NSPredicate(format: "title == %@ OR label == %@", name, name)
        let radio = root.radioButtons.matching(predicate).firstMatch
        let tab = root.tabs.matching(predicate).firstMatch
        let btn = root.buttons.matching(predicate).firstMatch
        var found = radio
        wait("Missing segment: \(name)", timeout: timeout) {
            if radio.exists { found = radio; return true }
            if tab.exists { found = tab; return true }
            if btn.exists { found = btn; return true }
            return false
        }
        if reveal && !found.isHittable {
            revealInContent(found)
        }
        wait("Segment \(name) is hittable", timeout: timeout) { found.exists && found.isHittable }
        found.click()
        return found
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
        wait("Element must exist", timeout: timeout) { element.exists }
    }

    func text(_ value: String) -> XCUIElement {
        app.descendants(matching: .any).matching(NSPredicate(format: "label == %@ OR value == %@", value, value)).firstMatch
    }

    func wait(_ description: String, timeout: TimeInterval, condition: @escaping () -> Bool) {
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        while true {
            if condition() { return }
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            if remaining <= 0 {
                XCTFail(description)
                return
            }
            RunLoop.current.run(until: Date().addingTimeInterval(min(0.1, remaining)))
        }
    }
}
