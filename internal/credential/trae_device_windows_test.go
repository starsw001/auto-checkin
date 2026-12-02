//go:build windows

package credential

import "testing"

// TestTraeRegisteredDeviceID 验证只从 icube-dc 键名提取数字设备号。
func TestTraeRegisteredDeviceID(t *testing.T) {
	cases := []struct {
		name  string
		store map[string]any
		want  string
	}{
		{
			name:  "registered device from key name",
			store: map[string]any{"iCubeAuthInfo://icube-dc:1276992117801024": "encrypted", "telemetry.devDeviceId": "579d43f0-0710-4b78-adc5-86ea861635f3"},
			want:  "1276992117801024",
		},
		{
			name:  "ignore telemetry uuid",
			store: map[string]any{"telemetry.devDeviceId": "579d43f0-0710-4b78-adc5-86ea861635f3"},
			want:  "",
		},
		{
			name:  "ignore malformed device id",
			store: map[string]any{"iCubeAuthInfo://icube-dc:abc123": "encrypted"},
			want:  "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := traeRegisteredDeviceID(tc.store); got != tc.want {
				t.Fatalf("traeRegisteredDeviceID() = %q, want %q", got, tc.want)
			}
		})
	}
}
