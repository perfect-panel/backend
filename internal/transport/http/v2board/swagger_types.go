package v2board

// These types describe the legacy JSON wire format emitted by the adapter's
// maps. The underlying native PPanel DTOs use different fields and units.
type DataResponse struct {
	Data any `json:"data"`
}

type ErrorResponse struct {
	Message string `json:"message"`
	// Present for HTTP 422 validation failures.
	Errors map[string]any `json:"errors,omitempty"`
}

type SessionData struct {
	// Subscription token for the primary subscription, or an empty string.
	Token string `json:"token"`
	// Session credential for protected user endpoints.
	AuthData string `json:"auth_data"`
	IsAdmin  int    `json:"is_admin"`
}

type LoginState struct {
	IsLogin bool `json:"is_login"`
}

// Plan contains legacy prices in minor currency units and traffic capacity in GiB.
type Plan struct {
	ID                 int64  `json:"id"`
	GroupID            int64  `json:"group_id"`
	Name               string `json:"name"`
	Content            string `json:"content"`
	TransferEnable     int64  `json:"transfer_enable"`
	DeviceLimit        *int64 `json:"device_limit" extensions:"x-nullable"`
	SpeedLimit         *int64 `json:"speed_limit" extensions:"x-nullable"`
	CapacityLimit      *int64 `json:"capacity_limit" extensions:"x-nullable"`
	Show               int    `json:"show"`
	Sort               int64  `json:"sort"`
	Renew              int    `json:"renew"`
	MonthPrice         *int64 `json:"month_price" extensions:"x-nullable"`
	QuarterPrice       *int64 `json:"quarter_price" extensions:"x-nullable"`
	HalfYearPrice      *int64 `json:"half_year_price" extensions:"x-nullable"`
	YearPrice          *int64 `json:"year_price" extensions:"x-nullable"`
	TwoYearPrice       *int64 `json:"two_year_price" extensions:"x-nullable"`
	ThreeYearPrice     *int64 `json:"three_year_price" extensions:"x-nullable"`
	OnetimePrice       *int64 `json:"onetime_price" extensions:"x-nullable"`
	ResetPrice         *int64 `json:"reset_price" extensions:"x-nullable"`
	ResetTrafficMethod int    `json:"reset_traffic_method"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

type AccountInfo struct {
	Email             string  `json:"email"`
	UUID              string  `json:"uuid"`
	PlanID            *int64  `json:"plan_id" extensions:"x-nullable"`
	TransferEnable    int64   `json:"transfer_enable"`
	DeviceLimit       *int64  `json:"device_limit" extensions:"x-nullable"`
	ExpiredAt         *int64  `json:"expired_at" extensions:"x-nullable"`
	CreatedAt         int64   `json:"created_at"`
	LastLoginAt       int64   `json:"last_login_at"`
	Balance           int64   `json:"balance"`
	CommissionBalance int64   `json:"commission_balance"`
	CommissionRate    *int64  `json:"commission_rate" extensions:"x-nullable"`
	TelegramID        *int64  `json:"telegram_id" extensions:"x-nullable"`
	AvatarURL         *string `json:"avatar_url" extensions:"x-nullable"`
	Banned            int     `json:"banned"`
	AutoRenewal       int     `json:"auto_renewal"`
	RemindExpire      int     `json:"remind_expire"`
	RemindTraffic     int     `json:"remind_traffic"`
	Discount          *int64  `json:"discount" extensions:"x-nullable"`
}

type SubscriptionInfo struct {
	Email          string `json:"email"`
	Token          string `json:"token"`
	UUID           string `json:"uuid"`
	SubscribeURL   string `json:"subscribe_url"`
	PlanID         *int64 `json:"plan_id" extensions:"x-nullable"`
	Plan           *Plan  `json:"plan,omitempty"`
	ExpiredAt      *int64 `json:"expired_at" extensions:"x-nullable"`
	Upload         int64  `json:"u"`
	Download       int64  `json:"d"`
	TransferEnable int64  `json:"transfer_enable"`
	DeviceLimit    *int64 `json:"device_limit" extensions:"x-nullable"`
	AliveIP        int    `json:"alive_ip"`
	ResetDay       *int   `json:"reset_day" extensions:"x-nullable"`
	AllowNewPeriod string `json:"allow_new_period"`
}

type OrderInfo struct {
	TradeNo                 string  `json:"trade_no"`
	Status                  int     `json:"status" enums:"0,1,2,3"`
	Type                    int     `json:"type" enums:"1,2,4,9"`
	Period                  string  `json:"period"`
	PlanID                  int64   `json:"plan_id"`
	Plan                    *Plan   `json:"plan,omitempty"`
	PaymentID               *int64  `json:"payment_id" extensions:"x-nullable"`
	TotalAmount             int64   `json:"total_amount"`
	HandlingAmount          *int64  `json:"handling_amount" extensions:"x-nullable"`
	DiscountAmount          *int64  `json:"discount_amount" extensions:"x-nullable"`
	BalanceAmount           *int64  `json:"balance_amount" extensions:"x-nullable"`
	PaidAt                  *int64  `json:"paid_at" extensions:"x-nullable"`
	CreatedAt               int64   `json:"created_at"`
	UpdatedAt               int64   `json:"updated_at"`
	InviteUserID            *int64  `json:"invite_user_id" extensions:"x-nullable"`
	CouponID                *int64  `json:"coupon_id" extensions:"x-nullable"`
	CallbackNo              *string `json:"callback_no" extensions:"x-nullable"`
	SurplusAmount           *int64  `json:"surplus_amount" extensions:"x-nullable"`
	RefundAmount            *int64  `json:"refund_amount" extensions:"x-nullable"`
	SurplusOrderIDs         []int64 `json:"surplus_order_ids" extensions:"x-nullable"`
	CommissionStatus        int     `json:"commission_status"`
	CommissionBalance       int64   `json:"commission_balance"`
	ActualCommissionBalance *int64  `json:"actual_commission_balance" extensions:"x-nullable"`
	TryOutPlanID            int64   `json:"try_out_plan_id,omitempty"`
	Bonus                   int64   `json:"bounus,omitempty"`
	GetAmount               int64   `json:"get_amount,omitempty"`
}

type CheckoutResponse struct {
	// -1 for a paid balance order, 0 for a QR code, 1 for a redirect.
	Type int `json:"type" enums:"-1,0,1"`
	// Boolean true for balance, otherwise the QR payload or redirect URL string.
	Data any `json:"data"`
}

type PaymentMethod struct {
	ID                 int64   `json:"id"`
	Name               string  `json:"name"`
	Payment            string  `json:"payment"`
	Icon               *string `json:"icon" extensions:"x-nullable"`
	HandlingFeeFixed   *int64  `json:"handling_fee_fixed" extensions:"x-nullable"`
	HandlingFeePercent *int64  `json:"handling_fee_percent" extensions:"x-nullable"`
}

type InviteInfo struct {
	Codes []struct {
		ID        int64  `json:"id"`
		UserID    int64  `json:"user_id"`
		Code      string `json:"code"`
		Status    int    `json:"status"`
		PV        int    `json:"pv"`
		CreatedAt int64  `json:"created_at"`
		UpdatedAt int64  `json:"updated_at"`
	} `json:"codes"`
	// Registrations, total commission, pending commission (0), rate, available commission.
	Stat []int64 `json:"stat"`
}

type NoticeResponse struct {
	// Without id, an array of notices. With id, a single notice. Each has id, title, content, show, img_url, tags, created_at and updated_at.
	Data any `json:"data"`
	// Only included when listing notices.
	Total *int `json:"total,omitempty"`
}

type CouponInfo struct {
	ID               int64    `json:"id"`
	Code             string   `json:"code"`
	Name             string   `json:"name"`
	Type             int      `json:"type"`
	Value            int64    `json:"value"`
	Show             int      `json:"show"`
	StartedAt        int64    `json:"started_at"`
	EndedAt          int64    `json:"ended_at"`
	CreatedAt        int64    `json:"created_at"`
	UpdatedAt        int64    `json:"updated_at"`
	LimitUse         *int     `json:"limit_use" extensions:"x-nullable"`
	LimitUseWithUser *int     `json:"limit_use_with_user" extensions:"x-nullable"`
	LimitPlanIDs     []int64  `json:"limit_plan_ids" extensions:"x-nullable"`
	LimitPeriod      []string `json:"limit_period" extensions:"x-nullable"`
}

type NodeConfig struct {
	ServerPort uint16 `json:"server_port"`
	BaseConfig struct {
		PushInterval           int64  `json:"push_interval"`
		PullInterval           int64  `json:"pull_interval"`
		NodeReportMinTraffic   *int64 `json:"node_report_min_traffic,omitempty"`
		DeviceOnlineMinTraffic *int64 `json:"device_online_min_traffic,omitempty"`
	} `json:"base_config"`
	Network               string         `json:"network,omitempty"`
	TLS                   int            `json:"tls,omitempty" enums:"0,1,2"`
	TLSSettings           map[string]any `json:"tls_settings,omitempty" extensions:"x-nullable"`
	Flow                  *string        `json:"flow,omitempty" extensions:"x-nullable"`
	Cipher                *string        `json:"cipher,omitempty" extensions:"x-nullable"`
	ServerKey             string         `json:"server_key,omitempty"`
	Obfs                  *string        `json:"obfs,omitempty" extensions:"x-nullable"`
	CongestionControl     *string        `json:"congestion_control,omitempty" extensions:"x-nullable"`
	ZeroRTTHandshake      bool           `json:"zero_rtt_handshake,omitempty"`
	UpMbps                int64          `json:"up_mbps,omitempty"`
	DownMbps              int64          `json:"down_mbps,omitempty"`
	IgnoreClientBandwidth bool           `json:"ignore_client_bandwidth,omitempty"`
	PaddingScheme         []string       `json:"padding_scheme,omitempty" extensions:"x-nullable"`
	Encryption            *string        `json:"encryption,omitempty" extensions:"x-nullable"`
	EncryptionSettings    map[string]any `json:"encryption_settings,omitempty" extensions:"x-nullable"`
}

type UniProxyConfig struct {
	NodeConfig
	NetworkSettings map[string]any `json:"networkSettings,omitempty" extensions:"x-nullable"`
	ObfsSettings    map[string]any `json:"obfs_settings,omitempty" extensions:"x-nullable"`
	ObfsPassword    *string        `json:"obfs-password,omitempty" extensions:"x-nullable"`
	Host            string         `json:"host,omitempty"`
	ServerName      string         `json:"server_name,omitempty"`
	Version         int            `json:"version,omitempty"`
}

type V2NodeConfig struct {
	NodeConfig
	Protocol        string         `json:"protocol"`
	ListenIP        string         `json:"listen_ip"`
	NetworkSettings map[string]any `json:"network_settings" extensions:"x-nullable"`
	ObfsPassword    *string        `json:"obfs_password" extensions:"x-nullable"`
}

type NodeUsers struct {
	Users []user `json:"users"`
}

type OnlineCounts struct {
	Alive map[string]int64 `json:"alive"`
}

// TrafficReport maps each legacy user ID to [upload bytes, download bytes].
type TrafficReport map[string][2]int64

// OnlineReport maps each legacy user ID to its list of IP addresses.
type OnlineReport map[string][]string

type GuestConfig struct {
	TOSURL        *string `json:"tos_url" extensions:"x-nullable"`
	IsEmailVerify int     `json:"is_email_verify"`
	IsInviteForce int     `json:"is_invite_force"`
	// Zero when disabled, otherwise a list of email suffixes.
	EmailWhitelistSuffix any     `json:"email_whitelist_suffix"`
	IsRecaptcha          int     `json:"is_recaptcha"`
	RecaptchaSiteKey     *string `json:"recaptcha_site_key" extensions:"x-nullable"`
	AppDescription       *string `json:"app_description" extensions:"x-nullable"`
	AppURL               *string `json:"app_url" extensions:"x-nullable"`
	Logo                 *string `json:"logo" extensions:"x-nullable"`
}

type UserSiteConfig struct {
	IsTelegram                   int      `json:"is_telegram"`
	TelegramDiscussLink          *string  `json:"telegram_discuss_link" extensions:"x-nullable"`
	StripePK                     *string  `json:"stripe_pk" extensions:"x-nullable"`
	WithdrawMethods              []string `json:"withdraw_methods"`
	WithdrawClose                int      `json:"withdraw_close"`
	Currency                     string   `json:"currency"`
	CurrencySymbol               string   `json:"currency_symbol"`
	CommissionDistributionEnable int      `json:"commission_distribution_enable"`
	CommissionDistributionL1     *int     `json:"commission_distribution_l1" extensions:"x-nullable"`
	CommissionDistributionL2     *int     `json:"commission_distribution_l2" extensions:"x-nullable"`
	CommissionDistributionL3     *int     `json:"commission_distribution_l3" extensions:"x-nullable"`
}
