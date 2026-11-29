package navigation

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkFileNavigationReads(b *testing.B) {
	for _, size := range []int{1, MaxMenus} {
		b.Run(fmt.Sprintf("menus-%d", size), func(b *testing.B) {
			store, err := NewFileStore("", false)
			if err != nil {
				b.Fatal(err)
			}
			for i := 1; i <= size; i++ {
				menu := Menu{ID: int64(i), Version: 1, Name: fmt.Sprint(i), Slug: fmt.Sprint(i)}
				if i == 1 {
					menu.Locations = []string{LocationPrimary}
				}
				for j := 1; j <= MaxItemsPerMenu; j++ {
					menu.Items = append(menu.Items, Item{ID: int64(i*100 + j), MenuID: int64(i), Label: "Entry", URL: "/", Position: j})
				}
				store.menus[menu.ID] = menu
			}
			for _, parallel := range []bool{false, true} {
				b.Run(fmt.Sprintf("parallel-%v", parallel), func(b *testing.B) {
					ctx := context.Background()
					b.ReportAllocs()
					read := func() {
						if _, err := store.Snapshot(ctx); err != nil {
							b.Fatal(err)
						}
					}
					if parallel {
						b.RunParallel(func(pb *testing.PB) {
							for pb.Next() {
								read()
							}
						})
					} else {
						for b.Loop() {
							read()
						}
					}
				})
			}
		})
	}
}
