package cli

import (
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

func attachFamilyFlags(cmd *cobra.Command, members *write.FamilyMembers) {
	cmd.Flags().StringVar(&members.Father, "father", "", "Optional father ID or handle; an omitted parent stays unknown")
	cmd.Flags().StringVar(&members.Mother, "mother", "", "Optional mother ID or handle; an omitted parent stays unknown")
	cmd.Flags().StringArrayVar(&members.Children, "child", nil, "Child ID or handle (repeatable; duplicates are ignored)")
	cmd.Flags().StringVar(&members.FatherRelation, "father-relation", "Birth", "Children's relationship to the father, e.g. Birth or Adopted")
	cmd.Flags().StringVar(&members.MotherRelation, "mother-relation", "Birth", "Children's relationship to the mother, e.g. Birth or Adopted")
	cmd.Flags().StringArrayVar(&members.ChildCitations, "child-citation", nil, "Citation ID or handle supporting each child relationship (repeatable)")
	cmd.Flags().StringArrayVar(&members.ChildNotes, "child-note", nil, "Note ID or handle supporting each child relationship (repeatable)")
}
