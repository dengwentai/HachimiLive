use crate::display::{DisplayTarget, RectI32};
use crate::wire::{AXSnapshotItem, CaptureAXSnapshotResult};
use std::collections::{HashSet, VecDeque};
use std::ffi::c_void;
use std::time::{Duration, Instant};
use windows::Win32::Foundation::HWND;
use windows::Win32::UI::Accessibility::{
    ExpandCollapseState_Expanded, IUIAutomation, IUIAutomationCacheRequest, IUIAutomationElement,
    IUIAutomationExpandCollapsePattern, IUIAutomationScrollPattern,
    IUIAutomationSelectionItemPattern, IUIAutomationTogglePattern, IUIAutomationValuePattern,
    ToggleState_On, TreeScope_Element, UIA_AriaRolePropertyId, UIA_BoundingRectanglePropertyId,
    UIA_ButtonControlTypeId, UIA_CheckBoxControlTypeId, UIA_ComboBoxControlTypeId,
    UIA_ControlTypePropertyId, UIA_EditControlTypeId,
    UIA_ExpandCollapseExpandCollapseStatePropertyId, UIA_ExpandCollapsePatternId,
    UIA_HelpTextPropertyId, UIA_HyperlinkControlTypeId, UIA_IsEnabledPropertyId,
    UIA_IsOffscreenPropertyId, UIA_IsPasswordPropertyId, UIA_MenuItemControlTypeId,
    UIA_NamePropertyId, UIA_RadioButtonControlTypeId, UIA_ScrollHorizontalScrollPercentPropertyId,
    UIA_ScrollHorizontallyScrollablePropertyId, UIA_ScrollPatternId,
    UIA_ScrollVerticalScrollPercentPropertyId, UIA_ScrollVerticallyScrollablePropertyId,
    UIA_SelectionItemIsSelectedPropertyId, UIA_SelectionItemPatternId, UIA_SliderControlTypeId,
    UIA_SpinnerControlTypeId, UIA_SplitButtonControlTypeId, UIA_TabItemControlTypeId,
    UIA_TogglePatternId, UIA_ToggleToggleStatePropertyId, UIA_ValuePatternId,
    UIA_ValueValuePropertyId,
};

pub const MAX_ITEMS: usize = 90;
pub const MAX_LABEL_CHARS: usize = 40;
pub const MAX_VALUE_CHARS: usize = 24;
const MAX_DEPTH: usize = 14;
const MAX_VISITED: usize = 650;
const WALK_BUDGET: Duration = Duration::from_millis(150);

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RawAXControl {
    pub role: &'static str,
    pub label: String,
    pub value: Option<String>,
    pub disabled: bool,
    pub checked: Option<bool>,
    pub selected: bool,
    pub expanded: bool,
    pub x: i32,
    pub y: i32,
}

pub fn normalize_uia_control_type(
    control_type_id: i32,
    aria_role: &str,
    height_px: i32,
) -> Option<&'static str> {
    if aria_role.eq_ignore_ascii_case("switch") {
        return Some("switch");
    }
    match control_type_id {
        id if id == UIA_ButtonControlTypeId.0 || id == UIA_SplitButtonControlTypeId.0 => {
            Some("button")
        }
        id if id == UIA_HyperlinkControlTypeId.0 => Some("link"),
        id if id == UIA_EditControlTypeId.0 => {
            if aria_role.eq_ignore_ascii_case("textbox") && height_px >= 60 {
                Some("textarea")
            } else {
                Some("input")
            }
        }
        id if id == UIA_ComboBoxControlTypeId.0 => Some("combobox"),
        id if id == UIA_CheckBoxControlTypeId.0 => Some("checkbox"),
        id if id == UIA_RadioButtonControlTypeId.0 => Some("radio"),
        id if id == UIA_TabItemControlTypeId.0 => Some("tab"),
        id if id == UIA_MenuItemControlTypeId.0 => Some("menuitem"),
        id if id == UIA_SliderControlTypeId.0 || id == UIA_SpinnerControlTypeId.0 => Some("slider"),
        _ => None,
    }
}

pub fn clean_ax_text(raw: &str, max_chars: usize) -> String {
    let mut out = String::new();
    let mut char_count = 0usize;
    let mut truncated = false;
    let mut need_space = false;

    for token in raw.split_whitespace() {
        if token.is_empty() {
            continue;
        }
        if need_space {
            if char_count >= max_chars {
                truncated = true;
                break;
            }
            out.push(' ');
            char_count += 1;
        }
        for ch in token.chars() {
            if char_count >= max_chars {
                truncated = true;
                break;
            }
            out.push(ch);
            char_count += 1;
        }
        if truncated {
            break;
        }
        need_space = true;
    }

    if truncated {
        out.push('…');
    }
    out
}

pub fn format_ax_snapshot(
    controls: &[RawAXControl],
    more_below: bool,
    more_right: bool,
) -> CaptureAXSnapshotResult {
    struct Entry {
        key: String,
        line: String,
        x: i32,
        y: i32,
    }

    let mut seen_pts: HashSet<(String, i32, i32)> = HashSet::new();
    let mut entries: Vec<Entry> = Vec::with_capacity(controls.len().min(MAX_ITEMS));

    for ctrl in controls {
        let role = ctrl.role;
        let pt_key = (role.to_string(), ctrl.x / 4, ctrl.y / 4);
        if !seen_pts.insert(pt_key) {
            continue;
        }

        let label = clean_ax_text(&ctrl.label, MAX_LABEL_CHARS);
        let mut states: Vec<String> = Vec::new();
        if ctrl.disabled {
            states.push("disabled".to_string());
        }
        if let Some(checked) = ctrl.checked {
            states.push(if checked { "checked" } else { "unchecked" }.to_string());
        }
        if ctrl.selected {
            states.push("selected".to_string());
        }
        if ctrl.expanded {
            states.push("expanded".to_string());
        }
        if let Some(raw_val) = ctrl.value.as_deref() {
            let val = clean_ax_text(raw_val, MAX_VALUE_CHARS);
            if !val.is_empty() {
                states.push(format!("val=\"{val}\""));
            }
        }

        let mut line = String::from(role);
        if !label.is_empty() {
            line.push_str(" \"");
            line.push_str(&label);
            line.push('"');
        }
        if !states.is_empty() {
            line.push_str(" [");
            line.push_str(&states.join(","));
            line.push(']');
        }
        line.push_str(&format!(" ({},{})", ctrl.x, ctrl.y));

        let key = format!("{role}|{label}|{}", ctrl.y / 12);
        entries.push(Entry {
            key,
            line,
            x: ctrl.x,
            y: ctrl.y,
        });
    }

    entries.sort_by(|a, b| {
        (a.y / 12)
            .cmp(&(b.y / 12))
            .then_with(|| a.x.cmp(&b.x))
            .then_with(|| a.y.cmp(&b.y))
    });

    let items = entries
        .into_iter()
        .take(MAX_ITEMS)
        .map(|e| AXSnapshotItem {
            key: e.key,
            line: e.line,
        })
        .collect();

    CaptureAXSnapshotResult {
        items,
        more_below,
        more_right,
    }
}

fn build_cache_request(uia: &IUIAutomation) -> Option<IUIAutomationCacheRequest> {
    unsafe {
        let req = uia.CreateCacheRequest().ok()?;
        let _ = req.SetTreeScope(TreeScope_Element);
        for prop in [
            UIA_ControlTypePropertyId,
            UIA_NamePropertyId,
            UIA_HelpTextPropertyId,
            UIA_BoundingRectanglePropertyId,
            UIA_IsEnabledPropertyId,
            UIA_IsOffscreenPropertyId,
            UIA_IsPasswordPropertyId,
            UIA_AriaRolePropertyId,
            UIA_ValueValuePropertyId,
            UIA_ToggleToggleStatePropertyId,
            UIA_SelectionItemIsSelectedPropertyId,
            UIA_ExpandCollapseExpandCollapseStatePropertyId,
            UIA_ScrollVerticalScrollPercentPropertyId,
            UIA_ScrollHorizontalScrollPercentPropertyId,
            UIA_ScrollVerticallyScrollablePropertyId,
            UIA_ScrollHorizontallyScrollablePropertyId,
        ] {
            let _ = req.AddProperty(prop);
        }
        for pat in [
            UIA_ValuePatternId,
            UIA_TogglePatternId,
            UIA_SelectionItemPatternId,
            UIA_ExpandCollapsePatternId,
            UIA_ScrollPatternId,
        ] {
            let _ = req.AddPattern(pat);
        }
        Some(req)
    }
}

pub fn capture_uia_snapshot(
    uia: &IUIAutomation,
    root_hwnds: &[isize],
    target: &DisplayTarget,
) -> CaptureAXSnapshotResult {
    if root_hwnds.is_empty() || target.bounds.width() <= 0 || target.bounds.height() <= 0 {
        return CaptureAXSnapshotResult::default();
    }

    let Some(cache_req) = build_cache_request(uia) else {
        return CaptureAXSnapshotResult::default();
    };
    let Ok(walker) = (unsafe { uia.ControlViewWalker() }) else {
        return CaptureAXSnapshotResult::default();
    };

    let deadline = Instant::now() + WALK_BUDGET;
    let mut controls: Vec<RawAXControl> = Vec::with_capacity(MAX_ITEMS);
    let mut more_below = false;
    let mut more_right = false;
    let mut visited = 0usize;

    let mut queue: VecDeque<(IUIAutomationElement, usize)> = VecDeque::new();
    for &raw_hwnd in root_hwnds {
        if raw_hwnd == 0 {
            continue;
        }
        let hwnd = HWND(raw_hwnd as *mut c_void);
        if let Ok(root_el) = unsafe { uia.ElementFromHandleBuildCache(hwnd, &cache_req) } {
            queue.push_back((root_el, 0));
        }
    }

    while let Some((el, depth)) = queue.pop_front() {
        if visited >= MAX_VISITED || Instant::now() >= deadline {
            break;
        }
        visited += 1;

        let rect_opt = unsafe { el.CachedBoundingRectangle().ok() }.map(RectI32::from_win);
        let is_offscreen = unsafe { el.CachedIsOffscreen().map(|b| b.as_bool()).unwrap_or(false) };

        if !more_below || !more_right {
            if let Ok(scroll) =
                unsafe { el.GetCachedPatternAs::<IUIAutomationScrollPattern>(UIA_ScrollPatternId) }
            {
                if !more_below {
                    let scrollable = unsafe {
                        scroll
                            .CachedVerticallyScrollable()
                            .map(|b| b.as_bool())
                            .unwrap_or(false)
                    };
                    if scrollable {
                        if let Ok(pct) = unsafe { scroll.CachedVerticalScrollPercent() } {
                            if (0.0..98.0).contains(&pct) {
                                more_below = true;
                            }
                        }
                    }
                }
                if !more_right {
                    let scrollable = unsafe {
                        scroll
                            .CachedHorizontallyScrollable()
                            .map(|b| b.as_bool())
                            .unwrap_or(false)
                    };
                    if scrollable {
                        if let Ok(pct) = unsafe { scroll.CachedHorizontalScrollPercent() } {
                            if (0.0..98.0).contains(&pct) {
                                more_right = true;
                            }
                        }
                    }
                }
            }
        }

        if let Some(rect) = rect_opt {
            if !is_offscreen
                && rect.width() >= 4
                && rect.height() >= 4
                && rect.intersects(target.bounds)
            {
                let ct_id = unsafe { el.CachedControlType().map(|c| c.0).unwrap_or(0) };
                let aria_role = unsafe { el.CachedAriaRole().map(|s| s.to_string()).unwrap_or_default() };

                if let Some(role) = normalize_uia_control_type(ct_id, &aria_role, rect.height()) {
                    let mid_x = (rect.left + rect.right) as f64 / 2.0;
                    let mid_y = (rect.top + rect.bottom) as f64 / 2.0;
                    let (lx, ly) = target.screen_to_local(mid_x, mid_y);

                    let name = unsafe { el.CachedName().map(|s| s.to_string()).unwrap_or_default() };
                    let label = if !name.trim().is_empty() {
                        name
                    } else {
                        unsafe { el.CachedHelpText().map(|s| s.to_string()).unwrap_or_default() }
                    };

                    let disabled = unsafe {
                        el.CachedIsEnabled()
                            .map(|b| !b.as_bool())
                            .unwrap_or(false)
                    };
                    let is_password = unsafe {
                        el.CachedIsPassword()
                            .map(|b| b.as_bool())
                            .unwrap_or(false)
                    };

                    let checked = if matches!(role, "checkbox" | "radio" | "switch") {
                        unsafe {
                            el.GetCachedPatternAs::<IUIAutomationTogglePattern>(UIA_TogglePatternId)
                                .ok()
                                .and_then(|t| t.CachedToggleState().ok())
                                .map(|st| st == ToggleState_On)
                        }
                    } else {
                        None
                    };

                    let selected = unsafe {
                        el.GetCachedPatternAs::<IUIAutomationSelectionItemPattern>(
                            UIA_SelectionItemPatternId,
                        )
                        .ok()
                        .and_then(|s| s.CachedIsSelected().ok())
                        .map(|b| b.as_bool())
                        .unwrap_or(false)
                    };

                    let expanded = unsafe {
                        el.GetCachedPatternAs::<IUIAutomationExpandCollapsePattern>(
                            UIA_ExpandCollapsePatternId,
                        )
                        .ok()
                        .and_then(|e| e.CachedExpandCollapseState().ok())
                        .map(|st| st == ExpandCollapseState_Expanded)
                        .unwrap_or(false)
                    };

                    let value = if !is_password
                        && matches!(role, "input" | "textarea" | "combobox" | "slider")
                    {
                        unsafe {
                            el.GetCachedPatternAs::<IUIAutomationValuePattern>(UIA_ValuePatternId)
                                .ok()
                                .and_then(|v| v.CachedValue().ok())
                                .map(|s| s.to_string())
                                .filter(|s| !s.trim().is_empty())
                        }
                    } else {
                        None
                    };

                    controls.push(RawAXControl {
                        role,
                        label,
                        value,
                        disabled,
                        checked,
                        selected,
                        expanded,
                        x: lx,
                        y: ly,
                    });
                }
            }
        }

        if depth < MAX_DEPTH {
            let mut child = unsafe { walker.GetFirstChildElementBuildCache(&el, &cache_req).ok() };
            while let Some(c) = child {
                if visited + queue.len() >= MAX_VISITED * 2 || Instant::now() >= deadline {
                    break;
                }
                let next = unsafe { walker.GetNextSiblingElementBuildCache(&c, &cache_req).ok() };
                queue.push_back((c, depth + 1));
                child = next;
            }
        }
    }

    format_ax_snapshot(&controls, more_below, more_right)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normalizes_uia_control_types_and_aria_switch() {
        assert_eq!(
            normalize_uia_control_type(UIA_ButtonControlTypeId.0, "", 32),
            Some("button")
        );
        assert_eq!(
            normalize_uia_control_type(UIA_ButtonControlTypeId.0, "switch", 24),
            Some("switch")
        );
        assert_eq!(
            normalize_uia_control_type(UIA_EditControlTypeId.0, "textbox", 28),
            Some("input")
        );
        assert_eq!(
            normalize_uia_control_type(UIA_EditControlTypeId.0, "textbox", 96),
            Some("textarea")
        );
        assert_eq!(
            normalize_uia_control_type(UIA_MenuItemControlTypeId.0, "", 24),
            Some("menuitem")
        );
        assert_eq!(normalize_uia_control_type(50020, "", 20), None);
    }

    #[test]
    fn cleans_and_truncates_whitespace_and_unicode() {
        assert_eq!(clean_ax_text("  Save \n  Draft \t now ", 40), "Save Draft now");
        assert_eq!(clean_ax_text("你好世界测试文本", 4), "你好世界…");
    }

    #[test]
    fn formats_dedups_sorts_and_caps_snapshot() {
        let controls = vec![
            RawAXControl {
                role: "button",
                label: "Submit".to_string(),
                value: None,
                disabled: false,
                checked: None,
                selected: false,
                expanded: false,
                x: 400,
                y: 200,
            },
            RawAXControl {
                role: "button",
                label: "Duplicate Near".to_string(),
                value: None,
                disabled: false,
                checked: None,
                selected: false,
                expanded: false,
                x: 402,
                y: 201,
            },
            RawAXControl {
                role: "input",
                label: "Email".to_string(),
                value: Some("alice@example.com".to_string()),
                disabled: false,
                checked: None,
                selected: false,
                expanded: false,
                x: 200,
                y: 100,
            },
            RawAXControl {
                role: "checkbox",
                label: "Agree".to_string(),
                value: None,
                disabled: true,
                checked: Some(true),
                selected: false,
                expanded: false,
                x: 120,
                y: 202,
            },
        ];

        let snap = format_ax_snapshot(&controls, true, false);
        assert!(snap.more_below);
        assert!(!snap.more_right);
        assert_eq!(snap.items.len(), 3);
        assert_eq!(
            snap.items[0].line,
            "input \"Email\" [val=\"alice@example.com\"] (200,100)"
        );
        assert_eq!(
            snap.items[1].line,
            "checkbox \"Agree\" [disabled,checked] (120,202)"
        );
        assert_eq!(snap.items[2].line, "button \"Submit\" (400,200)");
    }

    #[test]
    fn caps_items_at_max_items() {
        let controls: Vec<RawAXControl> = (0..120)
            .map(|i| RawAXControl {
                role: "button",
                label: format!("Btn {i}"),
                value: None,
                disabled: false,
                checked: None,
                selected: false,
                expanded: false,
                x: (i % 10) * 50,
                y: (i / 10) * 40,
            })
            .collect();
        let snap = format_ax_snapshot(&controls, false, true);
        assert_eq!(snap.items.len(), MAX_ITEMS);
        assert!(snap.more_right);
    }
}
