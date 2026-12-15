package protocol

import "testing"

func TestPermissionModeMethods(t *testing.T) {
	tests := []struct {
		name         string
		mode         PermissionMode
		valid        bool
		isDangerous  bool
		loosensGuard bool
		strictness   uint8
	}{
		{
			name:         "plan",
			mode:         PermissionPlan,
			valid:        true,
			isDangerous:  false,
			loosensGuard: false,
			strictness:   0,
		},
		{
			name:         "default",
			mode:         PermissionDefault,
			valid:        true,
			isDangerous:  false,
			loosensGuard: false,
			strictness:   1,
		},
		{
			name:         "accept_edits",
			mode:         PermissionAcceptEdits,
			valid:        true,
			isDangerous:  false,
			loosensGuard: true,
			strictness:   2,
		},
		{
			name:         "auto",
			mode:         PermissionAuto,
			valid:        true,
			isDangerous:  false,
			loosensGuard: true,
			strictness:   3,
		},
		{
			name:         "bypass",
			mode:         PermissionBypass,
			valid:        true,
			isDangerous:  true,
			loosensGuard: true,
			strictness:   4,
		},
		{
			name:         "unknown",
			mode:         PermissionMode("custom-unknown"),
			valid:        false,
			isDangerous:  false,
			loosensGuard: true,
			strictness:   1,
		},
		{
			name:         "empty",
			mode:         PermissionMode(""),
			valid:        false,
			isDangerous:  false,
			loosensGuard: true,
			strictness:   1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.mode.Valid(); got != tc.valid {
				t.Errorf("PermissionMode(%q).Valid() = %v, want %v", tc.mode, got, tc.valid)
			}
			if got := tc.mode.IsDangerous(); got != tc.isDangerous {
				t.Errorf("PermissionMode(%q).IsDangerous() = %v, want %v", tc.mode, got, tc.isDangerous)
			}
			if got := tc.mode.LoosensGuard(); got != tc.loosensGuard {
				t.Errorf("PermissionMode(%q).LoosensGuard() = %v, want %v", tc.mode, got, tc.loosensGuard)
			}
			if got := tc.mode.Strictness(); got != tc.strictness {
				t.Errorf("PermissionMode(%q).Strictness() = %d, want %d", tc.mode, got, tc.strictness)
			}
		})
	}
}
