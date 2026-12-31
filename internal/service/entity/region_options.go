package entity

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// RegionOption describes one province, city or district using its region code.
type RegionOption struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Parent string `json:"parent"`
	Level  int    `json:"level"`
}

// Administrative codes distributed by @province-city-china/data 9.0.0 under MIT.
//
//go:embed regiondata/regions.json
var regionData []byte

var regionOptions, regionByCode, regionChildren = loadRegionOptions()

func loadRegionOptions() ([]RegionOption, map[string]RegionOption, map[string]bool) {
	var options []RegionOption
	if err := json.Unmarshal(regionData, &options); err != nil {
		panic(fmt.Sprintf("invalid embedded administrative codes: %v", err))
	}
	byCode := make(map[string]RegionOption, len(options))
	children := make(map[string]bool)
	for _, option := range options {
		byCode[option.Code] = option
		children[option.Parent] = true
	}
	return options, byCode, children
}

// RegionOptions returns the embedded province, city and district catalog.
func RegionOptions() []RegionOption { return regionOptions }

func validRegionCode(code string, level int) bool {
	option, exists := regionByCode[code]
	if !exists {
		return false
	}
	if option.Level > level {
		if level == 2 && option.Level == 3 && regionByCode[option.Parent].Level == 1 {
			for _, child := range regionOptions {
				if child.Parent == option.Parent && child.Level == 2 {
					return true
				}
			}
		}
		return false
	}
	if option.Level == level || !regionChildren[code] {
		return true
	}
	if level == 2 && option.Level == 1 {
		// Municipalities without a separate prefecture-level code use the
		// municipality's code for the city-level selection.
		for _, child := range regionOptions {
			if child.Parent == code && child.Level == 2 {
				return false
			}
		}
		return true
	}
	return false
}
