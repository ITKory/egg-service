package game

import "time"

const themeSurgeDuration = 16 * time.Second

type EventCode string

const (
	EventGravity     EventCode = "GRAVITY_FAIL"
	EventInversion   EventCode = "INVERSION"
	EventBureaucracy EventCode = "BUREAUCRACY"
	EventChaos       EventCode = "CHAOS"
	EventEcho        EventCode = "ECHO"
	EventSignalLoss  EventCode = "SIGNAL_LOSS"
	EventPortal      EventCode = "PORTAL"
	EventNightShift  EventCode = "NIGHT_SHIFT"
	EventThemeSurge  EventCode = "THEME_SURGE"
)

type EventDefinition struct {
	Code     EventCode
	Name     string
	Duration time.Duration
	Weight   float64
	Message  string
}

var eventRegistry = [...]EventDefinition{
	{
		Code:     EventGravity,
		Name:     "Gravity Failure",
		Duration: 15 * time.Second,
		Weight:   0.10,
		Message:  "Gravity is offline. Catch the egg!",
	},
	{
		Code:     EventInversion,
		Name:     "Inversion",
		Duration: 10 * time.Second,
		Weight:   0.08,
		Message:  "The portal's colors are inverted. Keep clicking!",
	},
	{
		Code:     EventBureaucracy,
		Name:     "Bureaucracy",
		Duration: 20 * time.Second,
		Weight:   0.04,
		Message:  "Accept the user agreement to resume clicking.",
	},
	{
		Code:     EventChaos,
		Name:     "Chaos",
		Duration: 12 * time.Second,
		Weight:   0.08,
		Message:  "The panels are shaking. Hold on to the egg!",
	},
	{
		Code:     EventEcho,
		Name:     "Echo Chamber",
		Duration: 10 * time.Second,
		Weight:   0.14,
		Message:  "Every click leaves a trail of eggs.",
	},
	{
		Code:     EventSignalLoss,
		Name:     "Signal Loss",
		Duration: 9 * time.Second,
		Weight:   0.10,
		Message:  "The feed is breaking up. Watch for drifting strips.",
	},
	{
		Code:     EventPortal,
		Name:     "Split Horizon",
		Duration: 12 * time.Second,
		Weight:   0.13,
		Message:  "Two portals. One egg. Keep clicking!",
	},
	{
		Code:     EventNightShift,
		Name:     "Night Shift",
		Duration: 14 * time.Second,
		Weight:   0.13,
		Message:  "The stars are out. Follow the spotlights.",
	},
	{
		Code:     EventThemeSurge,
		Name:     "Theme Surge",
		Duration: themeSurgeDuration,
		Weight:   0.20,
		Message:  "Your theme has a special challenge. Watch the egg!",
	},
}
