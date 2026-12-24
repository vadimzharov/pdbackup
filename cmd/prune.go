package cmd

import (
	"github.com/spf13/cobra"
	"github.com/vadimzharov/pdbackup/internal/config"
	"github.com/vadimzharov/pdbackup/internal/kopia"
)

var pruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "Expire snapshots and run full repository maintenance",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if err := cfg.ValidateForList(); err != nil {
			return err
		}
		claim, err := cmd.Flags().GetBool("claim-maintenance")
		if err != nil {
			return err
		}
		return kopia.New(cfg).Prune(claim)
	},
}

func init() {
	pruneCmd.Flags().Bool("claim-maintenance", false, "Transfer maintenance ownership to the configured identity")
}
