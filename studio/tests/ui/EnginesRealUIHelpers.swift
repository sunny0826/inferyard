import Darwin
import Metal
import XCTest

@MainActor
extension EnginesRealUITests {
    func hasNativeAppleMetalGPU() -> Bool {
        var vmm: Int32 = 0
        var size = MemoryLayout<Int32>.size
        if sysctlbyname("kern.hv_vmm_present", &vmm, &size, nil, 0) == 0 && vmm != 0 {
            return false
        }
        guard let device = MTLCreateSystemDefaultDevice() else {
            return false
        }
        let name = device.name
        return name.hasPrefix("Apple")
            && !name.localizedCaseInsensitiveContains("paravirt")
            && !name.localizedCaseInsensitiveContains("virtual")
    }
    @discardableResult
    private func selectPopUpMatchingOption(
        menuLabel: String,
        predicate: NSPredicate,
        timeout: TimeInterval
    ) -> (matchedRow: Bool, label: String) {
        let menu = app.popUpButtons[menuLabel].firstMatch
        wait("Menu \(menuLabel) exists and is enabled", timeout: timeout) {
            menu.exists && menu.isEnabled
        }
        revealIfNeeded(menu)
        if !menu.isHittable {
            dismissFloatingNotificationsIfPresent()
        }
        let list = app.scrollViews[menuLabel].firstMatch
        if !list.exists {
            menu.click()
        }
        expectExists(list, timeout: 10)
        RunLoop.current.run(until: Date().addingTimeInterval(0.35))
        let rowItem = list.tableRows.matching(predicate).firstMatch
        let textItem = list.staticTexts.matching(predicate).firstMatch
        var item = rowItem
        var matchedRow = true
        wait("Menu \(menuLabel) option matching \(predicate) exists", timeout: 10) {
            if rowItem.exists {
                item = rowItem
                matchedRow = true
                return true
            }
            if textItem.exists {
                item = textItem
                matchedRow = false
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
        let pickedLabel: String
        if matchedRow {
            pickedLabel = item.label.isEmpty ? item.title : item.label
        } else {
            pickedLabel = item.label.isEmpty ? String(describing: item.value ?? "") : item.label
        }
        XCTAssertFalse(pickedLabel.isEmpty, "Selected option in \(menuLabel) must expose a non-empty label")
        item.click()
        wait("Menu \(menuLabel) closes", timeout: 5) { !list.exists }
        return (matchedRow, pickedLabel)
    }

    func chooseMenuOption(menuLabel: String, exactItem: String, timeout: TimeInterval) {
        let pred = NSPredicate(format: "label == %@ OR title == %@", exactItem, exactItem)
        _ = selectPopUpMatchingOption(menuLabel: menuLabel, predicate: pred, timeout: timeout)
        let menu = app.popUpButtons[menuLabel].firstMatch
        wait("Menu \(menuLabel) reflects \(exactItem)", timeout: 5) {
            menu.exists && String(describing: menu.value ?? "") == exactItem
        }
    }

    func expectedBenchmarkBackendBadge(family: String, displayName: String) -> String {
        if family == "vllm" && displayName.lowercased().contains("+cpu") {
            return "CPU"
        }
        if family == "llama-cpp" {
            let home = ProcessInfo.processInfo.environment["INFERYARD_ENGINES_UI_HOME"] ?? ""
            let enginesRoot = URL(fileURLWithPath: home)
                .deletingLastPathComponent()
                .appendingPathComponent("workspace/engines", isDirectory: true)
            let fm = FileManager.default
            var foundHasMetal: Bool?
            if let children = try? fm.contentsOfDirectory(
                at: enginesRoot,
                includingPropertiesForKeys: [.isDirectoryKey],
                options: [.skipsHiddenFiles]
            ) {
                for child in children.sorted(by: { $0.lastPathComponent < $1.lastPathComponent })
                where child.lastPathComponent.hasPrefix("llama-cpp") {
                    let receiptURL = child.appendingPathComponent(".inferyard-managed-engine.json")
                    guard let data = try? Data(contentsOf: receiptURL),
                          let doc = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                          (doc["install_mode"] as? String) == "binary",
                          let ver = doc["version"] as? String,
                          !ver.isEmpty,
                          !ver.contains("b10743") else {
                        continue
                    }
                    if let enumerator = fm.enumerator(at: child, includingPropertiesForKeys: nil) {
                        for case let fileURL as URL in enumerator where fileURL.lastPathComponent == "llama-server" {
                            let resolved = fileURL.resolvingSymlinksInPath()
                            var isDir: ObjCBool = false
                            guard fm.fileExists(atPath: resolved.path, isDirectory: &isDir), !isDir.boolValue else {
                                continue
                            }
                            let metalDylib = resolved.deletingLastPathComponent()
                                .appendingPathComponent("libggml-metal.dylib")
                            foundHasMetal = fm.fileExists(atPath: metalDylib.path)
                            break
                        }
                    }
                    if foundHasMetal != nil { break }
                }
            }
            XCTAssertNotNil(foundHasMetal, "Upgraded llama-server binary must exist under \(enginesRoot.path)")
            return (foundHasMetal == true) ? "GPU · Metal" : "CPU"
        }
        return "GPU · Metal"
    }

    func chooseMenuPrefixOption(
        menuLabel: String,
        prefix: String,
        excluding: String?,
        expectedBackendBadge: ((String) -> String?)? = nil,
        timeout: TimeInterval
    ) {
        let bracketPrefix = "] " + prefix
        let pred: NSPredicate
        if let excluding, !excluding.isEmpty {
            let bracketExcl = "] " + excluding
            pred = NSPredicate(
                format: "((label BEGINSWITH %@ OR (label BEGINSWITH '[' AND label CONTAINS %@)) AND label != %@ AND NOT (label ENDSWITH %@)) OR ((title BEGINSWITH %@ OR (title BEGINSWITH '[' AND title CONTAINS %@)) AND title != %@ AND NOT (title ENDSWITH %@))",
                prefix, bracketPrefix, excluding, bracketExcl,
                prefix, bracketPrefix, excluding, bracketExcl
            )
        } else {
            pred = NSPredicate(
                format: "label BEGINSWITH %@ OR (label BEGINSWITH '[' AND label CONTAINS %@) OR title BEGINSWITH %@ OR (title BEGINSWITH '[' AND title CONTAINS %@)",
                prefix, bracketPrefix, prefix, bracketPrefix
            )
        }
        let picked = selectPopUpMatchingOption(menuLabel: menuLabel, predicate: pred, timeout: timeout)
        let strippedDisplay: String
        if picked.matchedRow, picked.label.hasPrefix("["), let closeRange = picked.label.range(of: "] ") {
            strippedDisplay = String(picked.label[closeRange.upperBound...])
        } else {
            strippedDisplay = picked.label
        }
        XCTAssertTrue(
            strippedDisplay.hasPrefix(prefix),
            "Expected \(prefix)... display text in \(menuLabel), got \(strippedDisplay)"
        )
        let badge = expectedBackendBadge?(strippedDisplay)
        let expectedValue = badge.map { "[\($0)] \(strippedDisplay)" } ?? strippedDisplay
        if picked.matchedRow {
            XCTAssertEqual(
                picked.label,
                expectedValue,
                "Expected popup row label \(expectedValue) in \(menuLabel), got \(picked.label)"
            )
        }
        if let excluding, !excluding.isEmpty {
            XCTAssertTrue(
                strippedDisplay != excluding && expectedValue != excluding && !expectedValue.hasSuffix("] \(excluding)"),
                "Excluded option \(excluding) must not be selected in \(menuLabel): \(expectedValue)"
            )
        }
        let menu = app.popUpButtons[menuLabel].firstMatch
        wait("Menu \(menuLabel) reflects \(expectedValue)", timeout: 5) {
            menu.exists && String(describing: menu.value ?? "") == expectedValue
        }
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
