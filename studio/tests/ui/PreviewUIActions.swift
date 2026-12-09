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
            if !list.exists { trigger.click() }
            if !poll(timeout: 2.0, condition: { list.exists }) {
                if attempt < 2 { continue }
                expectExists(list, timeout: 3)
            }
            RunLoop.current.run(until: Date().addingTimeInterval(0.4))
            let option = list.staticTexts[label].firstMatch
            var clicked = false
            for _ in 0..<16 {
                let viewport = list.frame.insetBy(dx: 0, dy: 4)
                let frame = option.frame
                if !frame.isEmpty && viewport.contains(frame) {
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
            if clicked && poll(timeout: 2.0, pollInterval: 0.05, condition: {
                (app.dialogs.firstMatch.exists && !trigger.exists)
                    || (trigger.exists && String(describing: trigger.value ?? "") == label)
            }) {
                currentScene = label
                return
            }
            if attempt == 2 {
                let currentVal = trigger.exists ? String(describing: trigger.value) : "<modal-obscured>"
                XCTFail("Scene option could not be selected: \(label), current: \(currentVal), option: \(option.frame), list: \(list.frame)")
            }
        }
    }

    var contentScrollView: XCUIElement {
        let scrollViews = screenshotWindow.children(matching: .scrollView)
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

    func expandFold(_ label: String) {
        let triangle = app.disclosureTriangles[label]
        if triangle.exists {
            revealInContent(triangle)
            triangle.click()
            return
        }
        click(label)
    }

    func expectBundleLabels() {
        expectText("测评题集")
        expectText("· 中文综合能力")
        expectText("· SVG 动画绘图测评题集")
    }

    func prepareSpeed() {
        selectTab("长上下文速度")
        expectText("zh-context-speed · 5 次测量 · 每次输出 256 token")
    }

    func expectFirstUseGuide() {
        expectText("运行环境尚未就绪")
        expectExists(app.buttons["配置"], timeout: 5)
        expectExists(app.buttons["准备环境"], timeout: 5)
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
        let displayLabel: String = {
            guard optionLabel.hasPrefix("["), let closeRange = optionLabel.range(of: "] ") else {
                return optionLabel
            }
            return String(optionLabel[closeRange.upperBound...])
        }()
        _ = selectPopUpMatchingOption(
            menuLabel: fieldLabel,
            predicate: NSPredicate(format: "label == %@ OR title == %@", optionLabel, optionLabel),
            textPredicate: NSPredicate(format: "label == %@ OR value == %@", displayLabel, displayLabel),
            timeout: 10,
            closeDescription: closeDescription,
            assertNonEmptyLabel: false
        )
        let trigger = app.popUpButtons[fieldLabel].firstMatch
        wait("\(fieldLabel) reflects selected value \(optionLabel)", timeout: 5) {
            trigger.exists && String(describing: trigger.value ?? "") == optionLabel
        }
    }

    func chooseEngine(_ label: String) {
        chooseRichSelectOption(fieldLabel: "引擎", optionLabel: label, closeDescription: "engine selection closes")
    }

    func chooseModel(_ label: String) {
        chooseRichSelectOption(fieldLabel: "测评模型", optionLabel: label, closeDescription: "model selection closes")
    }

    func openMenu(_ label: String) {
        let button = app.popUpButtons[label].firstMatch
        wait("popup button \(label) is enabled", timeout: 5) { button.exists && button.isEnabled }
        button.click()
    }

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
}
