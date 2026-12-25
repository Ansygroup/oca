Add-Type -AssemblyName PresentationFramework
Add-Type -AssemblyName PresentationCore
Add-Type -AssemblyName WindowsBase

[xml]$xaml = @"
<Window xmlns="http://schemas.microsoft.com/winfx/2006/xaml/presentation"
        xmlns:x="http://schemas.microsoft.com/winfx/2006/xaml"
        Title="P1-07 Windows UIA Smoke"
        Width="720" Height="760" WindowStartupLocation="CenterScreen">
  <ScrollViewer VerticalScrollBarVisibility="Auto">
    <StackPanel Margin="20">
      <TextBlock FontSize="20" Margin="0,0,0,12">P1-07 Windows UIA fixture</TextBlock>
      <TextBlock>Writable text</TextBlock>
      <TextBox x:Name="SemanticText" Height="32" Margin="0,4,0,10"
               AutomationProperties.Name="Semantic text input"
               AutomationProperties.AutomationId="semanticText" />
      <TextBlock>Protected password</TextBlock>
      <PasswordBox x:Name="ProtectedPassword" Password="Never serialize this value"
                   Height="32" Margin="0,4,0,10"
                   AutomationProperties.Name="Protected password input"
                   AutomationProperties.AutomationId="protectedPassword" />
      <Button x:Name="InvokeButton" Height="34" Margin="0,4,0,10"
              AutomationProperties.Name="Semantic invoke button"
              AutomationProperties.AutomationId="invokeButton">Invoke semantic action</Button>
      <CheckBox x:Name="SemanticToggle" Margin="0,4,0,10"
                AutomationProperties.Name="Semantic toggle"
                AutomationProperties.AutomationId="semanticToggle">Semantic toggle</CheckBox>
      <TextBlock>Range value</TextBlock>
      <Slider x:Name="SemanticRange" Minimum="0" Maximum="10" Value="2"
              SmallChange="1" LargeChange="2" Height="32" Margin="0,4,0,10"
              AutomationProperties.Name="Semantic range"
              AutomationProperties.AutomationId="semanticRange" />
      <ListBox x:Name="SemanticChoices" Height="78" Margin="0,4,0,10"
               AutomationProperties.Name="Semantic choices">
        <ListBoxItem AutomationProperties.Name="Semantic choice alpha">Alpha</ListBoxItem>
        <ListBoxItem AutomationProperties.Name="Semantic choice beta">Beta</ListBoxItem>
      </ListBox>
      <Expander x:Name="SemanticExpander" Header="Semantic expander" Margin="0,4,0,10"
                AutomationProperties.Name="Semantic expander"
                AutomationProperties.AutomationId="semanticExpander">
        <TextBlock Margin="12">Expanded content</TextBlock>
      </Expander>
      <ScrollViewer x:Name="SemanticScroll" Height="130" Margin="0,4,0,10"
                    VerticalScrollBarVisibility="Visible" CanContentScroll="False"
                    AutomationProperties.Name="Semantic scroll area"
                    AutomationProperties.AutomationId="semanticScroll">
        <StackPanel>
          <TextBlock Height="70">Scroll row 1</TextBlock>
          <TextBlock Height="70">Scroll row 2</TextBlock>
          <TextBlock Height="70">Scroll row 3</TextBlock>
          <TextBlock Height="70">Scroll row 4</TextBlock>
          <TextBlock Height="70">Scroll row 5</TextBlock>
          <TextBlock Height="70">Scroll row 6</TextBlock>
        </StackPanel>
      </ScrollViewer>
      <TextBlock x:Name="InvokeStatus" FontWeight="Bold">Invoked: 0</TextBlock>
    </StackPanel>
  </ScrollViewer>
</Window>
"@

$reader = New-Object System.Xml.XmlNodeReader $xaml
$window = [Windows.Markup.XamlReader]::Load($reader)
$button = $window.FindName("InvokeButton")
$status = $window.FindName("InvokeStatus")
$script:invokeCount = 0
$button.Add_Click({
    $script:invokeCount += 1
    $status.Text = "Invoked: $script:invokeCount"
})

$secondary = New-Object System.Windows.Window
$secondary.Title = "P1-07 Windows UIA Secondary"
$secondary.Width = 360
$secondary.Height = 180
$secondary.Content = "Second top-level window in the same PID"
[System.Windows.Automation.AutomationProperties]::SetName(
    $secondary,
    "P1-07 Windows UIA Secondary"
)
$secondary.WindowStartupLocation = "Manual"
$secondary.Left = 40
$secondary.Top = 40
$secondary.Show()

try {
    [void]$window.ShowDialog()
}
finally {
    $secondary.Close()
}
