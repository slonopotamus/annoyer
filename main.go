package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/tools/agenttoolset"
	jira "github.com/ctreminiom/go-atlassian/v2/jira/v2"
	"github.com/spf13/cobra"
	gitlab "gitlab.com/gitlab-org/api/client-go/v3"
)

const defaultPrompt = `
Produce a concise summary (2-5 sentences) note of the entire merge request if none exists yet: what it does and which areas it touches.
Only report issues you are confident about.
Compilation issues will be caught by CI, no need to report them.
Create messages in MR with your findings.
Check that changes address JIRA issue.
Use discussions for messages that demand reaction, use notes for messages that don't.
Add "🤖 AI-generated review" header in italic to your messages.
Use markers for issue severity:
* 🔴 [critical]
* 🟠 [high]
* 🟡 [medium]
* 🟢 [low]
Ignore CI status.
Resolve pre-existing AI reviews if they are no longer applicable.
If you find no issues blocking the merge, approve the merge request silently.`

func doMain(ctx context.Context, allowedRoots []string) error {
	gitlabToken := os.Getenv("GITLAB_TOKEN")
	if gitlabToken == "" {
		return fmt.Errorf("GITLAB_TOKEN env variable is not set")
	}

	gitlabUrl := os.Getenv("CI_SERVER_URL")
	if gitlabUrl == "" {
		return fmt.Errorf("CI_SERVER_URL env variable is not set")
	}

	gitlabProjectId := os.Getenv("CI_PROJECT_ID")
	if gitlabProjectId == "" {
		return fmt.Errorf("CI_PROJECT_ID env variable is not set")
	}

	git, err := gitlab.NewClient(gitlabToken, gitlab.WithBaseURL(gitlabUrl))
	if err != nil {
		return err
	}

	mergeRequestId, err := strconv.ParseInt(os.Getenv("CI_MERGE_REQUEST_IID"), 10, 64)
	if err != nil {
		return fmt.Errorf("unable to parse CI_MERGE_REQUEST_IID env variable: %w", err)
	}

	tools, err := newGitLabTools(git, gitlabProjectId)
	if err != nil {
		return err
	}

	if jiraToken := os.Getenv("JIRA_TOKEN"); jiraToken != "" {
		jiraUrl := os.Getenv("JIRA_URL")
		if jiraUrl == "" {
			return fmt.Errorf("JIRA_URL env variable is not set but JIRA_TOKEN is")
		}

		jiraClient, err := jira.New(nil, jiraUrl)
		if err != nil {
			return err
		}

		if jiraEmail := os.Getenv("JIRA_EMAIL"); jiraEmail != "" {
			jiraClient.Auth.SetBasicAuth(jiraEmail, jiraToken)
		} else {
			jiraClient.Auth.SetBearerToken(jiraToken)
		}

		jiraTools, err := newJiraTools(jiraClient)
		if err != nil {
			return err
		}
		tools = append(tools, jiraTools...)
	}

	anthropicClient := anthropic.NewClient()

	llmModel := os.Getenv("ANTHROPIC_MODEL")
	if llmModel == "" {
		models, err := anthropicClient.Models.List(ctx, anthropic.ModelListParams{})
		if err != nil {
			return err
		}

		if len(models.Data) == 0 {
			return fmt.Errorf("no models available")
		}
		llmModel = models.Data[0].ID
		log.Printf("ANTHROPIC_MODEL is not set, using %s", llmModel)
	}

	if len(allowedRoots) > 0 {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}

		agentEnv := agenttoolset.AgentToolContext{Workdir: wd, AllowedRoots: allowedRoots}
		tools = append(tools,
			agenttoolset.BetaReadTool(&agentEnv),
			agenttoolset.BetaGlobTool(&agentEnv),
			agenttoolset.BetaGrepTool(&agentEnv),
		)
	}

	gitRef := fmt.Sprintf("refs/merge-requests/%d/head", mergeRequestId)
	promptFile, resp, err := git.RepositoryFiles.GetRawFile(gitlabProjectId, "REVIEW.md", &gitlab.GetRawFileOptions{Ref: &gitRef})

	prompt := defaultPrompt
	if err != nil && (resp == nil || resp.StatusCode != http.StatusNotFound) {
		return err
	} else if len(promptFile) > 0 {
		prompt = string(promptFile)
	}

	return runLLM(ctx, anthropicClient, llmModel, []string{fmt.Sprintf("You are reviewing merge request %d", mergeRequestId), prompt}, tools)
}

func newAnnoyerCommand() *cobra.Command {
	var allowedRoots []string

	cmd := &cobra.Command{
		Use:           "annoyer",
		Short:         "Review a GitLab merge request with an LLM agent",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return doMain(cmd.Context(), allowedRoots)
		},
	}
	cmd.Flags().StringSliceVar(&allowedRoots, "allowed-roots", nil, "additional directories the file tools may access")
	return cmd
}

func main() {
	if err := newAnnoyerCommand().Execute(); err != nil {
		log.Fatal(err)
	}
}
