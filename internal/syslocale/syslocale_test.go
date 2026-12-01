package syslocale

import "testing"

func TestDetectFromEnvPrecedence(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{name: "empty defaults to english", env: nil, want: false},
		{name: "posix C is english", env: map[string]string{"LANG": "C.UTF-8"}, want: false},
		{name: "LANG zh_CN", env: map[string]string{"LANG": "zh_CN.UTF-8"}, want: true},
		{name: "LC_MESSAGES overrides LANG", env: map[string]string{"LANG": "zh_CN.UTF-8", "LC_MESSAGES": "en_US.UTF-8"}, want: false},
		{name: "LC_ALL overrides LC_MESSAGES and LANG", env: map[string]string{"LANG": "en_US.UTF-8", "LC_MESSAGES": "en_US.UTF-8", "LC_ALL": "zh_TW.UTF-8"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detectFromEnv(func(k string) string { return tc.env[k] })
			if got != tc.want {
				t.Fatalf("detectFromEnv(%v) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

func TestIsChineseLangID(t *testing.T) {
	if !isChineseLangID(0x0804) { // zh-CN
		t.Fatal("expected 0x0804 (zh-CN) to match Chinese")
	}
	if !isChineseLangID(0x0404) { // zh-TW
		t.Fatal("expected 0x0404 (zh-TW) to match Chinese")
	}
	if isChineseLangID(0x0409) { // en-US
		t.Fatal("expected 0x0409 (en-US) not to match Chinese")
	}
	if isChineseLangID(0x0411) { // ja-JP
		t.Fatal("expected 0x0411 (ja-JP) not to match Chinese")
	}
}

func TestIsChineseCallable(t *testing.T) {
	_ = IsChinese()
}
