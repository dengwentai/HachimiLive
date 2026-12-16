package main

import "strings"

func ensureVDDResolution1280x800(xmlContent string) string {
	if strings.Contains(xmlContent, "<width>1280</width>") &&
		strings.Contains(xmlContent, "<height>800</height>") {
		return xmlContent
	}
	const entry = "        <resolution>\n            <width>1280</width>\n            <height>800</height>\n            <refresh_rate>60</refresh_rate>\n        </resolution>\n"
	if idx := strings.Index(xmlContent, "<resolutions>"); idx >= 0 {
		insertAt := idx + len("<resolutions>")
		if insertAt < len(xmlContent) && xmlContent[insertAt] == '\r' {
			insertAt++
		}
		if insertAt < len(xmlContent) && xmlContent[insertAt] == '\n' {
			insertAt++
		}
		return xmlContent[:insertAt] + entry + xmlContent[insertAt:]
	}
	return xmlContent
}
