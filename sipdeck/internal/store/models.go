package store

import "time"

// State is the whole configuration. It is persisted as one JSON document.
type State struct {
	Version         int              `json:"version"`
	Settings        Settings         `json:"settings"`
	Users           []User           `json:"users"`
	Extensions      []Extension      `json:"extensions"`
	RingGroups      []RingGroup      `json:"ring_groups"`
	Phones          []Phone          `json:"phones"`
	Discovered      []Discovered     `json:"discovered"`
	KeyProfiles     []KeyProfile     `json:"key_profiles"`
	SettingProfiles []SettingProfile `json:"setting_profiles"`
	Trunks          []Trunk          `json:"trunks"`
	OutboundRoutes  []OutboundRoute  `json:"outbound_routes"`
	InboundRoutes   []InboundRoute   `json:"inbound_routes"`
	FeatureCodes    []FeatureCode    `json:"feature_codes"`
	Media           []Media          `json:"media"`
	MOHClasses      []MOHClass       `json:"moh_classes"`
	Wakeup          Wakeup           `json:"wakeup"`
	WakeupCalls     []WakeupCall     `json:"wakeup_calls"`
	Provisioning    Provisioning     `json:"provisioning"`
	Dirty           bool             `json:"dirty"`
	AppliedAt       *time.Time       `json:"applied_at,omitempty"`
}

type Settings struct {
	PBXHost         string   `json:"pbx_host"`         // address phones register to
	SIPPort         int      `json:"sip_port"`         // UDP/TCP listen port
	EnableTCP       bool     `json:"enable_tcp"`       //
	ExternalAddress string   `json:"external_address"` // public IP/host for NAT, optional
	LocalNets       []string `json:"local_nets"`       // CIDRs considered local
	RingSeconds     int      `json:"ring_seconds"`
	DefaultMOH      string   `json:"default_moh"` // MOH class id or "" for Asterisk default
	Language        string   `json:"language"`
	HAWebhookURL    string   `json:"ha_webhook_url"` // optional Home Assistant webhook
	VMFromEmail     string   `json:"vm_from_email"`
	VMMaxMessages   int      `json:"vm_max_messages"`
	VMMaxSeconds    int      `json:"vm_max_seconds"`
}

type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"password_hash"`
	CreatedAt    time.Time `json:"created_at"`
	PasswordAt   time.Time `json:"password_at"`
}

type Extension struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Name        string   `json:"name"`
	Secret      string   `json:"secret,omitempty"`
	Codecs      []string `json:"codecs"`
	MaxContacts int      `json:"max_contacts"`
	Outbound    bool     `json:"outbound"`      // may dial outbound routes
	CallerIDNum string   `json:"caller_id_num"` // outbound CID, optional
	Voicemail   bool     `json:"voicemail"`
	VMPin       string   `json:"vm_pin,omitempty"`
	Email       string   `json:"email"`
	MOHClass    string   `json:"moh_class"` // MOH class id, optional
	PickupGroup int      `json:"pickup_group"`
}

func (e *Extension) GetID() string   { return e.ID }
func (e *Extension) SetID(id string) { e.ID = id }

type RingGroup struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Name        string   `json:"name"`
	Members     []string `json:"members"` // extension ids
	RingSeconds int      `json:"ring_seconds"`
	Failover    *Dest    `json:"failover,omitempty"`
}

func (r *RingGroup) GetID() string   { return r.ID }
func (r *RingGroup) SetID(id string) { r.ID = id }

// Dest is a call destination used by feature codes, inbound routes and
// ring group failover.
type Dest struct {
	Type   string `json:"type"`   // extension|ringgroup|voicemail|trunk|playback|wakeup|hangup|moh
	Target string `json:"target"` // id of the extension/ringgroup/trunk/media/moh class
	Number string `json:"number"` // number to send on a trunk
}

type Phone struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	MAC              string     `json:"mac"`
	Vendor           string     `json:"vendor"` // yealink|grandstream|poly|generic
	Model            string     `json:"model"`
	IP               string     `json:"ip"`
	ExtensionID      string     `json:"extension_id"`
	KeyProfileID     string     `json:"key_profile_id"`
	SettingProfileID string     `json:"setting_profile_id"`
	KeyOverrides     []Key      `json:"key_overrides"` // if non-empty, replaces profile keys
	LastProvisioned  *time.Time `json:"last_provisioned,omitempty"`
}

func (p *Phone) GetID() string   { return p.ID }
func (p *Phone) SetID(id string) { p.ID = id }

type Discovered struct {
	ID        string    `json:"id"`
	MAC       string    `json:"mac"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Vendor    string    `json:"vendor"`
	Model     string    `json:"model"`
	Source    string    `json:"source"` // provisioning|scan|registration|security
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Ignored   bool      `json:"ignored"`
}

type Key struct {
	Type  string `json:"type"` // none|line|blf|speeddial|park|dtmf|voicemail|dnd|featurecode
	Value string `json:"value"`
	Label string `json:"label"`
}

type KeyProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Keys []Key  `json:"keys"`
}

func (k *KeyProfile) GetID() string   { return k.ID }
func (k *KeyProfile) SetID(id string) { k.ID = id }

type SettingProfile struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Settings map[string]string `json:"settings"`
}

func (s *SettingProfile) GetID() string   { return s.ID }
func (s *SettingProfile) SetID(id string) { s.ID = id }

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Trunk struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"` // telnyx|ai|homeassistant|generic
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Transport   string   `json:"transport"` // udp|tcp|tls
	Username    string   `json:"username"`
	Secret      string   `json:"secret,omitempty"`
	Register    bool     `json:"register"`
	FromDomain  string   `json:"from_domain"`
	CallerIDNum string   `json:"caller_id_num"`
	E164        bool     `json:"e164"`    // normalise NANP numbers to +1XXXXXXXXXX
	Match       []string `json:"match"`   // IPs/CIDRs/hosts that identify inbound calls
	Headers     []Header `json:"headers"` // custom SIP headers on outbound INVITE
	Codecs      []string `json:"codecs"`
	Enabled     bool     `json:"enabled"`
}

func (t *Trunk) GetID() string   { return t.ID }
func (t *Trunk) SetID(id string) { t.ID = id }

type OutboundRoute struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Patterns []string `json:"patterns"`
	Strip    int      `json:"strip"`
	Prepend  string   `json:"prepend"`
	Trunks   []string `json:"trunks"` // ordered failover
}

func (o *OutboundRoute) GetID() string   { return o.ID }
func (o *OutboundRoute) SetID(id string) { o.ID = id }

type InboundRoute struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	DID  string `json:"did"` // digits with optional leading +, or "any"
	Dest Dest   `json:"dest"`
}

func (i *InboundRoute) GetID() string   { return i.ID }
func (i *InboundRoute) SetID(id string) { i.ID = id }

type FeatureCode struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Action  string `json:"action"` // vm_own|vm_any|wakeup|echo|pickup|dnd|dest
	Dest    *Dest  `json:"dest,omitempty"`
	Enabled bool   `json:"enabled"`
	Builtin bool   `json:"builtin"`
}

func (f *FeatureCode) GetID() string   { return f.ID }
func (f *FeatureCode) SetID(id string) { f.ID = id }

type Media struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Category  string    `json:"category"` // moh|prompt|wakeup|greeting
	Seconds   float64   `json:"seconds"`
	Bytes     int64     `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type MOHClass struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Shuffle bool     `json:"shuffle"`
	Media   []string `json:"media"` // media ids, in order (used when not shuffled)
}

func (m *MOHClass) GetID() string   { return m.ID }
func (m *MOHClass) SetID(id string) { m.ID = id }

// Wakeup configures the wake-up call service.
type Wakeup struct {
	Enabled       bool        `json:"enabled"`
	SnoozeMinutes int         `json:"snooze_minutes"`
	MaxAttempts   int         `json:"max_attempts"`
	RetryMinutes  int         `json:"retry_minutes"`
	RingSeconds   int         `json:"ring_seconds"`
	CallerIDName  string      `json:"caller_id_name"`
	RootMenu      string      `json:"root_menu"` // menu id
	Prompts       Prompts     `json:"prompts"`
	Menus         []Menu      `json:"menus"`
	Characters    []Character `json:"characters"`
}

// Prompts are optional uploaded recordings; empty means a built-in Asterisk sound.
type Prompts struct {
	EnterTime string `json:"enter_time"`
	AMPM      string `json:"am_pm"`
	Repeat    string `json:"repeat"`
	Confirmed string `json:"confirmed"`
	Cancelled string `json:"cancelled"`
	Invalid   string `json:"invalid"`
	NoneSet   string `json:"none_set"`
	Goodbye   string `json:"goodbye"`
	WakeMenu  string `json:"wake_menu"` // "press 1 if you're awake, 2 to snooze"
}

type Menu struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Greeting string       `json:"greeting"` // media id
	Options  []MenuOption `json:"options"`
}

func (m *Menu) GetID() string   { return m.ID }
func (m *Menu) SetID(id string) { m.ID = id }

type MenuOption struct {
	Digit  string `json:"digit"`
	Action string `json:"action"` // character|menu|review|cancel_all|hangup
	Target string `json:"target"` // character or menu id
}

type Character struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Intro   string `json:"intro"`    // played when chosen
	AskTime string `json:"ask_time"` // overrides prompts.enter_time
	Confirm string `json:"confirm"`  // played after scheduling
	Wake    string `json:"wake"`     // the wake-up message itself
	Snooze  string `json:"snooze"`   // played when snoozing
	Goodbye string `json:"goodbye"`  // played once awake
}

func (c *Character) GetID() string   { return c.ID }
func (c *Character) SetID(id string) { c.ID = id }

type WakeupCall struct {
	ID          string    `json:"id"`
	ExtensionID string    `json:"extension_id"`
	CharacterID string    `json:"character_id"`
	Time        string    `json:"time"` // requested HH:MM (local time)
	At          time.Time `json:"at"`   // next fire time
	Snoozes     int       `json:"snoozes"`
	Repeat      string    `json:"repeat"` // once|daily|weekdays
	Status      string    `json:"status"` // scheduled|calling|done|missed|cancelled
	Attempts    int       `json:"attempts"`
	Source      string    `json:"source"` // phone|web
	CreatedAt   time.Time `json:"created_at"`
	LastResult  string    `json:"last_result"`
}

func (w *WakeupCall) GetID() string   { return w.ID }
func (w *WakeupCall) SetID(id string) { w.ID = id }

type Provisioning struct {
	Username string `json:"username"`
	Password string `json:"password"`
}
