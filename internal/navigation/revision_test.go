package navigation

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func navigationRevisionFixture() Snapshot {
	now := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	menu := Menu{ID: 1, Version: 3, Name: "Navigation", Slug: "navigation", Description: "Menu description", Locations: []string{LocationPrimary, LocationFooter}, CreatedAt: now, UpdatedAt: now,
		Items: []Item{{ID: 1, MenuID: 1, Type: TypeCategory, ObjectID: 2, Label: "Category", URL: "/explore/", Description: "Item description", Target: TargetSelf, Icon: "compass", Accent: "#123456", Presentation: PresentationStandard,
			Badge: Badge{Text: "New", Style: "bubble", Placement: "corner", Background: "#123456", Color: "#FFFFFF", BorderColor: "#123456", GradientTo: "#654321", FontSize: 11, Radius: 4, OffsetX: 1, OffsetY: 2}, CreatedAt: now, UpdatedAt: now}}}
	return snapshotFromMenus([]Menu{menu}, now)
}

func TestNavigationRevisionCoversStoredContent(t *testing.T) {
	// Fixed timestamps/version counters isolate fields missed by the old hash,
	// rather than allowing a coincidental clock or counter change to pass.
	cases := map[string]func(*Snapshot){
		"menu-name":         func(s *Snapshot) { s.Menus[0].Name += " changed" },
		"menu-description":  func(s *Snapshot) { s.Menus[0].Description += " changed" },
		"menu-created":      func(s *Snapshot) { s.Menus[0].CreatedAt = s.Menus[0].CreatedAt.Add(time.Second) },
		"menu-updated":      func(s *Snapshot) { s.Menus[0].UpdatedAt = s.Menus[0].UpdatedAt.Add(time.Second) },
		"item-type":         func(s *Snapshot) { s.Menus[0].Items[0].Type = TypePost },
		"item-object":       func(s *Snapshot) { s.Menus[0].Items[0].ObjectID++ },
		"item-description":  func(s *Snapshot) { s.Menus[0].Items[0].Description += " changed" },
		"item-target":       func(s *Snapshot) { s.Menus[0].Items[0].Target = TargetBlank },
		"item-rel":          func(s *Snapshot) { s.Menus[0].Items[0].Rel = "ugc" },
		"item-icon":         func(s *Snapshot) { s.Menus[0].Items[0].Icon = "house" },
		"item-presentation": func(s *Snapshot) { s.Menus[0].Items[0].Presentation = PresentationCards },
		"item-created":      func(s *Snapshot) { s.Menus[0].Items[0].CreatedAt = s.Menus[0].Items[0].CreatedAt.Add(time.Second) },
		"item-updated":      func(s *Snapshot) { s.Menus[0].Items[0].UpdatedAt = s.Menus[0].Items[0].UpdatedAt.Add(time.Second) },
		"registry-updated":  func(s *Snapshot) { s.UpdatedAt = s.UpdatedAt.Add(time.Second) },
	}
	// Exercise every badge option; new badge fields must also affect revisions.
	badgeType := reflect.TypeFor[Badge]()
	for i := range badgeType.NumField() {
		cases["badge-"+badgeType.Field(i).Name] = func(s *Snapshot) {
			field := reflect.ValueOf(&s.Menus[0].Items[0].Badge).Elem().Field(i)
			switch field.Kind() {
			case reflect.String:
				value := "#ABCDEF"
				switch badgeType.Field(i).Name {
				case "Text":
					value = "Changed"
				case "Style":
					value = "pill"
				case "Placement":
					value = "inline"
				}
				field.SetString(value)
			case reflect.Int:
				field.SetInt(field.Int() + 1)
			case reflect.Bool:
				field.SetBool(!field.Bool())
			default:
				t.Fatalf("unhandled badge field %s", badgeType.Field(i).Name)
			}
		}
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			before, after := navigationRevisionFixture(), navigationRevisionFixture()
			change(&after)
			if SnapshotRevision(before) == SnapshotRevision(after) {
				t.Fatal("changed content reused a registry revision")
			}
		})
	}
}

func TestNavigationRevisionStableAcrossJSONReload(t *testing.T) {
	before := navigationRevisionFixture()
	encoded, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	var after Snapshot
	if err := json.Unmarshal(encoded, &after); err != nil {
		t.Fatal(err)
	}
	// Populate map entries in the opposite order to ensure map iteration is not
	// part of the revision. The reload also drops time.Time's in-memory state.
	after.Locations = map[string]int64{}
	after.Locations[LocationFooter] = 1
	after.Locations[LocationPrimary] = 1
	for range 20 {
		if got := SnapshotRevision(after); got != SnapshotRevision(before) || len(got) != 16 {
			t.Fatalf("unstable or incompatible revision: %s", got)
		}
	}
}

// Protect the explicit bounded encoder when fields are added to the model.
// The property is about content identity; it does not depend on digest bytes.
func TestNavigationRevisionModelCoverage(t *testing.T) {
	for _, model := range []string{"menu", "item", "badge", "snapshot"} {
		fixture := navigationRevisionFixture()
		selectValue := func(s *Snapshot) reflect.Value {
			switch model {
			case "menu":
				return reflect.ValueOf(&s.Menus[0]).Elem()
			case "item":
				return reflect.ValueOf(&s.Menus[0].Items[0]).Elem()
			case "badge":
				return reflect.ValueOf(&s.Menus[0].Items[0].Badge).Elem()
			default:
				return reflect.ValueOf(s).Elem()
			}
		}
		typeOf := selectValue(&fixture).Type()
		for i := range typeOf.NumField() {
			fieldType := typeOf.Field(i).Type
			if fieldType.Kind() == reflect.Struct && fieldType != reflect.TypeFor[time.Time]() {
				continue // Nested Badge is exercised in its own group.
			}
			t.Run(fmt.Sprintf("%s/%s", model, typeOf.Field(i).Name), func(t *testing.T) {
				before, after := navigationRevisionFixture(), navigationRevisionFixture()
				field := selectValue(&after).Field(i)
				if fieldType == reflect.TypeFor[time.Time]() {
					field.Set(reflect.ValueOf(field.Interface().(time.Time).Add(time.Nanosecond)))
				} else {
					switch field.Kind() {
					case reflect.String:
						field.SetString(field.String() + "x")
					case reflect.Int, reflect.Int64:
						field.SetInt(field.Int() + 1)
					case reflect.Bool:
						field.SetBool(!field.Bool())
					case reflect.Slice:
						field.Set(field.Slice(0, field.Len()-1))
					case reflect.Map:
						field.SetMapIndex(reflect.ValueOf(LocationPrimary), reflect.ValueOf(int64(2)))
					default:
						t.Fatalf("unhandled field type %v", fieldType)
					}
				}
				if SnapshotRevision(before) == SnapshotRevision(after) {
					t.Fatal("model field omitted from registry revision")
				}
			})
		}
	}
}
