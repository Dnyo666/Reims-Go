package packetbridge

// Adapter 是可供 Npcap 使用的物理出口，只读枚举不会更改宿主网络配置。
type Adapter struct {
	Index       int    `json:"index"`
	GUID        string `json:"guid"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Speed       string `json:"speed"`
	Wireless    bool   `json:"wireless"`
}
