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

func TestPermissionModeLoosensFromAndWireDTOs(t *testing.T) {
	if !PermissionDefault.LoosensFrom(PermissionPlan) {
		t.Error("expected plan -> default to loosen guard")
	}
	if PermissionAuto.LoosensFrom(PermissionBypass) {
		t.Error("expected bypass -> auto to tighten guard, not loosen")
	}
	if PermissionDefault.LoosensFrom(PermissionDefault) {
		t.Error("expected default -> default not to loosen")
	}

	ref := NativeSourceRef{SourceID: "src-1", Generation: 2}
	sref := ref.SessionRef("thread-abc")
	if len(sref) != len("local-")+64 || sref[:6] != "local-" {
		t.Fatalf("unexpected SessionRef format: %q", sref)
	}
	if ref.SessionRef("thread-abc") != sref {
		t.Fatal("SessionRef must be deterministic")
	}
	if ref.SessionRef("thread-def") == sref {
		t.Fatal("SessionRef must vary by native thread id")
	}
}
