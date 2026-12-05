package hostos

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFormatDateDirectives(t *testing.T) {
	const limit = 1 << 30
	testCases := []struct {
		name   string
		date   time.Time
		format string
		want   string
	}{
		{
			name:   "ISO year before calendar year",
			date:   time.Date(2016, 1, 1, 0, 0, 0, 0, time.UTC),
			format: "%g|%G|%V|%U|%W",
			want:   "15|2015|53|00|00",
		},
		{
			name:   "Sunday starts week U",
			date:   time.Date(2017, 1, 1, 0, 0, 0, 0, time.UTC),
			format: "%g|%G|%V|%U|%W",
			want:   "16|2016|52|01|00",
		},
		{
			name:   "Monday reaches week W 53",
			date:   time.Date(2018, 12, 31, 0, 0, 0, 0, time.UTC),
			format: "%g|%G|%V|%U|%W",
			want:   "19|2019|01|52|53",
		},
		{
			name: "leap day and non-hour offset",
			date: time.Date(
				2000,
				2,
				29,
				0,
				0,
				0,
				0,
				time.FixedZone("NEPAL", 5*60*60+45*60),
			),
			format: "%F|%j|%z|%Z",
			want:   "2000-02-29|060|+0545|NEPAL",
		},
		{
			name:   "negative year padding",
			date:   time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC),
			format: "%Y|%C|%y",
			want:   "-001|-1|99",
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			got, tooLarge := FormatDate(test.format, test.date, limit)
			if tooLarge {
				t.Fatal("small date format exceeded construction limit")
			}
			if string(got) != test.want {
				t.Fatalf(
					"FormatDate(%q) = %q; want %q",
					test.format,
					got,
					test.want,
				)
			}
		})
	}
}

func TestFormatDateLongZoneAndMinimumInt(t *testing.T) {
	const limit = 1 << 30
	zone := strings.Repeat("Z", 256)
	date := time.Date(
		2020,
		1,
		2,
		3,
		4,
		5,
		0,
		time.FixedZone(zone, 0),
	)
	formatted, tooLarge := FormatDate("%+", date, limit)
	if tooLarge {
		t.Fatal("long timezone name exceeded construction limit")
	}
	if len(formatted) != datePlusLength(date) ||
		!strings.Contains(string(formatted), zone) {
		t.Fatalf("%%+ length/content = %d, %q", len(formatted), formatted)
	}

	minimumInt := -int(^uint(0)>>1) - 1
	got := string(appendDateInteger(nil, minimumInt, 2, '0'))
	want := strconv.FormatInt(int64(minimumInt), 10)
	if got != want {
		t.Fatalf("minimum integer format = %q; want %q", got, want)
	}
}
